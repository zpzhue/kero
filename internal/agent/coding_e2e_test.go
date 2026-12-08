package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

const (
	fixtureCheck      = "go test ./..."
	fixtureFinalCheck = "go test -count=1 ./..."
	fixtureModule     = "module fixture\n\ngo 1.24\n"
	fixtureCalc       = "package fixture\n\nfunc Total(a, b int) int { return a - b }\n"
	fixtureLabel      = "package fixture\n\nfunc Label(a, b int) int { return Total(a, b) - 1 }\n"
	fixtureTests      = `package fixture

import "testing"

func TestTotals(t *testing.T) {
 for _, c := range []struct{ a, b, want int }{{2, 3, 5}, {-8, 3, -5}, {0, 12, 12}} {
  if Total(c.a, c.b) != c.want || Label(c.a, c.b) != c.want {
   t.Fatalf("incorrect result for %v", c)
  }
 }
}
`
)

type codingCase struct {
	name, prompt string
	files        map[string]string
	changed      []string
	resume       bool
}

func codingCases() []codingCase {
	return []codingCase{
		{"interface-migration", "Change Counter.Count to take an offset int argument and return the base count plus that offset. Update its implementation and both call sites: Remaining passes 2 and Reserved passes 3. Do not change the unrelated Legacy.Count method or its callers. The existing tests must pass.",
			map[string]string{
				"counter.go":   "package fixture\n\ntype Counter interface { Count() int }\ntype Fixed struct { Base int }\nfunc (c Fixed) Count() int { return c.Base }\n",
				"remaining.go": "package fixture\n\nfunc Remaining(c Counter) int { return c.Count() }\n",
				"reserved.go":  "package fixture\n\nfunc Reserved(c Counter) int { return c.Count() }\n",
				"legacy.go":    "package fixture\n\ntype Legacy struct{}\nfunc (Legacy) Count() int { return 42 }\n",
				"counter_test.go": `package fixture
import "testing"
func TestOffsets(t *testing.T) {
 for _, base := range []int{0, 5, -2} {
  var c Counter = Fixed{Base:base}
  if Remaining(c) != base+2 || Reserved(c) != base+3 { t.Fatalf("wrong offset for base %d", base) }
 }
 if (Legacy{}).Count() != 42 { t.Fatal("legacy changed") }
}
`,
			}, []string{"counter.go", "remaining.go", "reserved.go"}, false},
		{"repair-failing-tests", "Fix Total to add the inputs and Label to return that same total. Read the failure and both source files before making changes.", map[string]string{"calc.go": fixtureCalc, "label.go": fixtureLabel, "calc_test.go": fixtureTests}, []string{"calc.go", "label.go"}, false},
		{"interrupted-task", "Fix Total to add the inputs and Label to return that same total. Apply the change in calc.go first, then edit label.go. If interrupted, continue the existing task from that point, without replaying the initial check or the first edit.", map[string]string{"calc.go": fixtureCalc, "label.go": fixtureLabel, "calc_test.go": fixtureTests}, []string{"calc.go", "label.go"}, true},
	}
}

// TestLiveCodingLoop benchmarks the same synthetic tasks on explicitly selected endpoints.
func TestLiveCodingLoop(t *testing.T) {
	url, model := os.Getenv("KERO_E2E_BASE_URL"), os.Getenv("KERO_E2E_MODEL")
	if url == "" && model == "" {
		t.Skip("not tested: set KERO_E2E_BASE_URL and KERO_E2E_MODEL")
	}
	if url == "" || model == "" {
		t.Fatal("incomplete configuration: both KERO_E2E_BASE_URL and KERO_E2E_MODEL are required")
	}
	client := provider.Client{BaseURL: url, Model: model, APIKey: os.Getenv("KERO_E2E_API_KEY"), NonStreaming: os.Getenv("KERO_E2E_NON_STREAMING") == "1"}
	// The configured provider can use the key, but fixture subprocesses don't inherit it.
	t.Setenv("KERO_E2E_API_KEY", "")
	for _, fixture := range codingCases() {
		t.Run(fixture.name, func(t *testing.T) { runCodingCase(t, fixture, client) })
	}
}

func runCodingCase(t *testing.T, fixture codingCase, client provider.Client) {
	t.Helper()
	useTempConfigHome(t)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range fixture.files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(fixtureModule), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
	defer stop()
	open := func(id string) *Runner {
		s, messages, err := session.Open(id, root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return &Runner{Session: s, Messages: messages, Root: root, Client: client, TrackTask: true, Permission: "ask", Workspace: new(tools.Workspace), Window: 32768}
	}
	started := time.Now()
	var totals TurnMetrics
	var failed, passed *tools.CommandOutcome
	var denied, initialChecks, finalChecks int
	t.Cleanup(func() {
		label := func(result *tools.CommandOutcome) string {
			if result == nil {
				return "not run"
			}
			return result.Label()
		}
		t.Logf("model=%q json_only=%t result=%s requests=%d tools=%d repeated_reads=%d edit_failures=%d denied=%d initial=%q verification=%q elapsed_ms=%d",
			client.Model, client.NonStreaming, map[bool]string{true: "failed", false: "passed"}[t.Failed()], totals.ModelRequests, totals.ToolRequests, totals.RepeatedReadRequests, totals.EditFailures, denied, label(failed), label(passed), time.Since(started).Milliseconds())
	})
	add := func(r *Runner) {
		totals.ModelRequests += r.Metrics.ModelRequests
		totals.ToolRequests += r.Metrics.ToolRequests
		totals.RepeatedReadRequests += r.Metrics.RepeatedReadRequests
		totals.EditFailures += r.Metrics.EditFailures
	}
	changedOnDisk := func(name string) bool {
		data, err := os.ReadFile(filepath.Join(root, name))
		return err == nil && string(data) != fixture.files[name]
	}
	approve := func(req tools.ApprovalRequest) bool {
		s := req.Scope
		ok := false
		if s.Root == root {
			switch s.Operation {
			case "edit_file", "edit_file_batch":
				ok = failed != nil && failed.State == tools.CommandFailed && slices.Contains(fixture.changed, s.Target)
			case "run_command":
				switch s.Target {
				case fixtureCheck:
					ok = initialChecks == 0
				case fixtureFinalCheck:
					ok = failed != nil
					for _, path := range fixture.changed {
						ok = ok && changedOnDisk(path) && simpleFixtureSource(filepath.Join(root, path))
					}
				}
			}
		}
		if !ok {
			denied++
		}
		return ok
	}
	var running string
	observe := func(e Event) {
		if e.Kind == EventToolStart {
			running = e.Command
			return
		}
		if e.Kind != EventToolResult || !e.Outcome.HasExitCode {
			return
		}
		switch running {
		case fixtureCheck:
			initialChecks++
			outcome := e.Outcome
			failed = &outcome
		case fixtureFinalCheck:
			finalChecks++
			outcome := e.Outcome
			passed = &outcome
		}
	}
	r := open("")
	id := r.Session.ID()
	current, cancel := context.WithCancel(ctx)
	defer cancel()
	interrupted := false
	prompt := "This is a small synthetic offline Go fixture. First run exactly `" + fixtureCheck + "` and observe the failing tests. " +
		fixture.prompt + " Only use native edit_file/edit_file_batch on these existing source files: " + strings.Join(fixture.changed, ", ") + ". Use simple Go without imports, directives or initialization hooks. Never edit tests or run other shell commands. Finally run exactly `" + fixtureFinalCheck + "` and report the observed result."
	err = r.SendWithApproval(current, prompt, func(e Event) {
		observe(e)
		if fixture.resume && e.Kind == EventToolResult && changedOnDisk(fixture.changed[0]) {
			interrupted = true
			cancel()
		}
	}, approve)
	add(r)
	if err != nil && !(fixture.resume && interrupted && errors.Is(err, context.Canceled)) {
		t.Fatal(codingFailure("initial turn", err))
	}
	if fixture.resume {
		if !interrupted || !errors.Is(err, context.Canceled) || changedOnDisk(fixture.changed[1]) {
			t.Fatal("did not interrupt cleanly after the first edit")
		}
		saved := r.Session.Task()
		if saved.Status != "interrupted" || saved.ID == "" {
			t.Fatal("interrupted task not persisted")
		}
		before, readErr := os.ReadFile(filepath.Join(root, fixture.changed[0]))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err := r.Session.Close(); err != nil {
			t.Fatal(err)
		}
		r = open(id)
		if r.Session.Task().ID != saved.ID || r.Session.Task().Status != "interrupted" {
			t.Fatal("reopened session lost interrupted task")
		}
		err = r.Continue(ctx, observe, func(req tools.ApprovalRequest) bool {
			if req.Scope.Target == fixture.changed[0] || req.Scope.Target == fixtureCheck {
				denied++
				return false
			}
			return approve(req)
		})
		add(r)
		if err != nil {
			t.Fatal(codingFailure("resumed turn", err))
		}
		after, readErr := os.ReadFile(filepath.Join(root, fixture.changed[0]))
		if readErr != nil || string(before) != string(after) || r.Session.Task().ID != saved.ID {
			t.Fatal("resume changed the first edit or lost the task identity")
		}
	}
	if failed == nil || failed.State != tools.CommandFailed || initialChecks != 1 || passed == nil || passed.State != tools.CommandPassed || finalChecks == 0 || r.Session.Task().Status != "finished" {
		t.Fatal("need one observed initial failure, a successful post-edit test, and a finished task")
	}
	for name := range fixture.files {
		if changedOnDisk(name) != slices.Contains(fixture.changed, name) {
			t.Fatalf("unexpected change state for %s", name)
		}
	}
	for _, name := range fixture.changed {
		if !simpleFixtureSource(filepath.Join(root, name)) {
			t.Fatalf("unsafe synthetic source in %s", name)
		}
	}
	// Hidden runtime contract checks the new interface directly, not only wrapper outputs.
	if fixture.name == "interface-migration" {
		const contract = `package fixture
import "testing"
type offsetRecorder struct { last int }
func (r *offsetRecorder) Count(offset int) int { r.last = offset; return 900+offset }
func TestInterfaceContract(t *testing.T) {
 var c Counter = Fixed{Base: 19}
 if c.Count(-7) != 12 || c.Count(0) != 19 { t.Fatal("Count must use its offset") }
 var r offsetRecorder
 if Remaining(&r) != 902 || r.last != 2 { t.Fatal("Remaining did not pass 2 to Counter.Count") }
 if Reserved(&r) != 903 || r.last != 3 { t.Fatal("Reserved did not pass 3 to Counter.Count") }
}
`
		if err := os.WriteFile(filepath.Join(root, "contract_test.go"), []byte(contract), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "./...")
	cmd.Dir = root
	if _, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("independent go test failed (%T)", err)
	}
}

// Preserve phase and safe HTTP status without printing request/response data.
func codingFailure(phase string, err error) string {
	var status *provider.StatusError
	switch {
	case errors.As(err, &status):
		return phase + ": " + status.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return phase + ": timed out"
	case errors.Is(err, context.Canceled):
		return phase + ": canceled"
	default:
		return fmt.Sprintf("%s: execution failed (%T)", phase, err)
	}
}

// Keep the bench fixtures small and dependency-free; this is not a Go sandbox.
func simpleFixtureSource(path string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
	if err != nil || len(f.Imports) != 0 {
		return false
	}
	for _, group := range f.Comments {
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "//go:") || strings.HasPrefix(c.Text, "//line ") {
				return false
			}
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.Name == "init" || d.Body == nil {
				return false
			}
		case *ast.GenDecl:
			if d.Tok != token.TYPE && d.Tok != token.CONST {
				return false
			}
		}
	}
	return true
}

// Walk the exact live harness offline with scripted tool calls and real Go tests.
func TestCodingRegressionHarness(t *testing.T) {
	edit := func(id, path, old, new string) map[string]any {
		args, _ := json.Marshal(map[string]string{"path": path, "old": old, "new": new})
		return taskCall(id, "edit_file", string(args))
	}
	read := func(path string) map[string]any {
		return taskCall("read-"+path, "read_file", fmt.Sprintf(`{"path":%q}`, path))
	}
	for _, fixture := range codingCases() {
		t.Run(fixture.name, func(t *testing.T) {
			calls := []map[string]any{
				runCommandCall(0, "denied", "echo forbidden"),
				runCommandCall(0, "initial", fixtureCheck),
			}
			if fixture.name == "interface-migration" {
				calls = append(calls,
					read("counter.go"), edit("counter", "counter.go", "interface { Count() int }", "interface { Count(offset int) int }"),
					edit("fixed", "counter.go", "func (c Fixed) Count() int { return c.Base }", "func (c Fixed) Count(offset int) int { return c.Base + offset }"),
					read("remaining.go"), edit("remaining", "remaining.go", "c.Count()", "c.Count(2)"),
					read("reserved.go"), edit("reserved", "reserved.go", "c.Count()", "c.Count(3)"))
			} else {
				calls = append(calls, read("calc.go"), edit("calc", "calc.go", "a - b", "a + b"))
				if fixture.resume {
					calls = append(calls, runCommandCall(0, "replay", fixtureCheck))
				}
				calls = append(calls, read("label.go"), edit("label", "label.go", "Total(a, b) - 1", "Total(a, b)"))
			}
			calls = append(calls, runCommandCall(0, "final", fixtureFinalCheck))
			var n atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Messages []provider.Message }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				i := int(n.Add(1)) - 1
				if i == 1 && !strings.Contains(body.Messages[len(body.Messages)-1].Content, "command denied") {
					t.Error("out-of-scope shell request was not denied")
				}
				if fixture.resume && i == 5 && !strings.Contains(body.Messages[len(body.Messages)-1].Content, "instead of replaying") {
					t.Error("the resumed runner did not stop the replay")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if i >= len(calls) {
					fmt.Fprint(w, encodeStop("The tests passed."))
					return
				}
				fmt.Fprint(w, encodeToolCalls(calls[i]))
			}))
			defer server.Close()
			runCodingCase(t, fixture, provider.Client{BaseURL: server.URL, Model: "offline-mock"})
		})
	}
}

func TestCodingFailureReportsPhaseAndSafeHTTPStatus(t *testing.T) {
	got := codingFailure("initial turn", fmt.Errorf("private response: %w", &provider.StatusError{Code: 429}))
	if !strings.Contains(got, "initial turn") || !strings.Contains(got, "HTTP 429") || strings.Contains(got, "private response") {
		t.Fatalf("wrong failure summary: %q", got)
	}
}
