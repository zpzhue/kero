package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

var complexPaths = []string{"internal/checkout/total.go", "internal/policy/rule.go", "internal/returns/credit.go"}

const complexContract = `package fixture
import (
  "testing"
  "fixture/internal/checkout"
  "fixture/internal/policy"
  "fixture/internal/returns"
  "fixture/internal/audit"
)
func TestFloor(t *testing.T) {
 for _, c:=range []struct{base,adjustment,total,credit int}{
  {-5,1,0,10}, {4,2,6,10}, {20,3,23,23}, {0,0,0,10},
 }{
  r:=policy.Fixed{Adjustment:c.adjustment}
  if got:=checkout.Total(r,c.base);got!=c.total { t.Errorf("total=%d want %d",got,c.total) }
  if got:=returns.Credit(r,c.base);got!=c.credit { t.Errorf("credit=%d want %d",got,c.credit) }
 }
 if audit.Evaluate(-2)!=-2 {t.Fatal("unrelated audit function changed")}
}
`

const complexHiddenContract = `package fixture
import (
 "testing"
 "fixture/internal/checkout"
 "fixture/internal/policy"
 "fixture/internal/returns"
)
type spy struct { count,floor int }
func (s *spy) Evaluate(count, floor int) int {s.count=count;s.floor=floor;return 100+floor}
func TestMigrationContract(t *testing.T) {
 var s spy
 if checkout.Total(&s,17)!=100 || s.count!=17 || s.floor!=0 {t.Fatal("checkout must pass 0")}
 if returns.Credit(&s,19)!=110 || s.count!=19 || s.floor!=10 {t.Fatal("returns must pass 10")}
 var r policy.Rule=policy.Fixed{Adjustment:3}
 if r.Evaluate(-8,-2)!=-2 || r.Evaluate(6,4)!=9 {t.Fatal("implementation must apply a configurable floor")}
}
`

// TestLiveComplexCodingLoop is opt-in and uses only synthetic Go source.
func TestLiveComplexCodingLoop(t *testing.T) {
	if os.Getenv("KERO_E2E_COMPLEX") != "1" {
		t.Skip("set KERO_E2E_COMPLEX=1 to run against a real model")
	}
	url, model := os.Getenv("KERO_E2E_BASE_URL"), os.Getenv("KERO_E2E_MODEL")
	if url == "" || model == "" {
		t.Fatal("KERO_E2E_BASE_URL and KERO_E2E_MODEL are required")
	}
	client := provider.Client{BaseURL: url, Model: model, APIKey: os.Getenv("KERO_E2E_API_KEY"), NonStreaming: os.Getenv("KERO_E2E_NON_STREAMING") == "1"}
	t.Setenv("KERO_E2E_API_KEY", "")
	runComplexCodingCase(t, client)
}

var complexPreviewFile = regexp.MustCompile(`(?m)^File ("[^"\n]+")$`)

func complexApprovalPaths(prompt string) (paths []string) {
	for _, raw := range complexPreviewFile.FindAllStringSubmatch(prompt, -1) {
		path, err := strconv.Unquote(raw[1])
		if err != nil {
			return nil
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

func runComplexCodingCase(t *testing.T, client provider.Client) {
	t.Helper()
	useTempConfigHome(t)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-p=3")
	ctx, stop := context.WithTimeout(context.Background(), 4*time.Minute)
	defer stop()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	git := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + filepath.Join(root, "disabled-hooks"), "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
		cmd.Dir = root
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v", args[0], err)
		}
		return b
	}
	const dirty = "internal/audit/pending.txt"
	const staged = "internal/audit/staged.txt"
	const untracked = "internal/audit/scratch.txt"
	fixture := map[string]string{
		"go.mod":                     fixtureModule,
		"contract_test.go":           complexContract,
		"internal/policy/rule.go":    "package policy\n\ntype Rule interface { Evaluate(count int) int }\ntype Fixed struct { Adjustment int }\nfunc (f Fixed) Evaluate(count int) int { return count + f.Adjustment }\n",
		"internal/checkout/total.go": "package checkout\n\nimport \"fixture/internal/policy\"\n\nfunc Total(r policy.Rule, count int) int { return r.Evaluate(count) }\n",
		"internal/returns/credit.go": "package returns\n\nimport \"fixture/internal/policy\"\n\nfunc Credit(r policy.Rule, count int) int { return r.Evaluate(count) }\n",
		"internal/audit/evaluate.go": "package audit\n\n// Evaluate is unrelated to the policy interface.\nfunc Evaluate(count int) int { return count }\n",
		dirty:                        "baseline\n", staged: "baseline\n",
	}
	// Include unrelated packages and same-name symbols so the model has to scope its edits.
	for i := range 48 {
		name := fmt.Sprintf("module%02d", i)
		fixture["internal/"+name+"/rule.go"] = "package " + name + "\n\nfunc Evaluate(count int) int { return count }\n"
	}
	for name, data := range fixture {
		write(name, data)
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "synthetic baseline")
	write(dirty, "user's unstaged draft\n")
	write(staged, "user's staged draft\n")
	git("add", staged)
	write(untracked, "user's untracked draft\n")
	oldIndex := git("diff", "--cached", "--binary")
	oldWorking := git("diff", "--binary", "--", dirty)
	s, messages, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := Runner{Session: s, Root: root, Messages: messages, Client: client, Workspace: new(tools.Workspace), TrackTask: true, Permission: "ask", Window: 32768}
	var failed, passed, approved, reviewAfterBatch bool
	var running string
	parentRequests := 0
	budgetExceeded := false
	nApprovals := 0
	observe := func(e Event) {
		if e.Kind == EventRequestStart {
			parentRequests++
			if parentRequests > 24 {
				budgetExceeded = true
				stop()
			}
		}
		if e.Kind == EventToolStart {
			running = e.Command
			if e.Tool == "delegate_readonly" {
				reviewAfterBatch = approved
				for _, p := range complexPaths {
					reviewAfterBatch = reviewAfterBatch && string(read(p)) != fixture[p]
				}
			}
		}
		if e.Kind != EventToolResult || !e.Outcome.HasExitCode {
			return
		}
		switch running {
		case fixtureCheck:
			failed = e.Outcome.State == tools.CommandFailed
		case fixtureFinalCheck:
			passed = e.Outcome.State == tools.CommandPassed
		}
	}
	approve := func(req tools.ApprovalRequest) bool {
		if req.Scope.Root == root && req.Scope.Operation == "run_command" {
			switch req.Scope.Target {
			case fixtureCheck:
				return !approved
			case fixtureFinalCheck:
				if !approved {
					return false
				}
				for _, p := range complexPaths {
					if !pureComplexSource(filepath.Join(root, p)) {
						return false
					}
				}
				return true
			}
		}
		if !failed || approved || !strings.HasPrefix(req.Prompt, "Apply edits to multiple files?\n") || !slices.Equal(complexApprovalPaths(req.Prompt), complexPaths) {
			return false
		}
		nApprovals++
		approved = true
		t.Log("approved one batch for three target files")
		return true
	}
	prompt := "Synthetic multi-package Go regression. First run exactly `" + fixtureCheck + "` and observe the failing tests. Migrate policy.Rule.Evaluate to take (count, floor int) and return max(count plus Fixed.Adjustment, floor). Checkout Total must pass 0; Returns Credit must pass 10. Read the three target Go files first, then apply all three in ONE multi_file_edit call with apply:true. The files are " + strings.Join(complexPaths, ", ") + ". Keep code simple: only the existing policy import in callers, no directives or init hooks. Do not edit any other paths, tests, or existing staged/unstaged/untracked changes. After applying, invoke a read-only review subagent exactly once with path internal, purpose review, asking it to read the three changed files and check that the intended floor flows through each caller and the unrelated audit Evaluate was not changed. Then run exactly `" + fixtureFinalCheck + "` and report the actual result. No other shell commands."
	err = r.SendWithApproval(ctx, prompt, observe, approve)
	task := s.Task()
	t.Logf("model=%q requests=%d tools=%d repeated_reads=%d edit_failures=%d elapsed=%s batch_approvals=%d children=%d", client.Model, r.Metrics.ModelRequests, r.Metrics.ToolRequests, r.Metrics.RepeatedReadRequests, r.Metrics.EditFailures, r.Metrics.Elapsed, nApprovals, len(task.Children))
	if budgetExceeded {
		t.Fatal("complex case exceeded 24 parent model requests")
	}
	if err != nil {
		t.Fatal(codingFailure("complex coding turn", err))
	}
	if !failed || !passed || nApprovals != 1 || task.Status != "finished" {
		t.Fatalf("expected failing test, single approved batch, then a passing test: failed=%t passed=%t approvals=%d task=%s", failed, passed, nApprovals, task.Status)
	}
	batchIndex, verifyIndex := -1, -1
	for i, a := range task.Actions {
		if a.Tool == "multi_file_edit" && a.Outcome == "applied" {
			batchIndex = i
		}
		if a.Tool == "run_command" && a.Target == fixtureFinalCheck && a.Outcome == "passed (exit 0)" {
			verifyIndex = i
		}
	}
	if batchIndex < 0 || verifyIndex <= batchIndex || !reviewAfterBatch {
		t.Fatal("task audit does not show an applied batch, subsequent review, and passing verification")
	}
	if len(task.Children) != 1 || task.Children[0].Purpose != "review" || task.Children[0].Status != "finished" || task.Children[0].ParentID != task.ID || strings.TrimSpace(task.Children[0].Result) == "" {
		if len(task.Children) == 1 {
			child := task.Children[0]
			if child.Status != "finished" {
				t.Logf("review failure: %s", child.Result)
			}
			t.Fatalf("read-only review audit: status=%q purpose=%q parent_linked=%t has_result=%t", child.Status, child.Purpose, child.ParentID == task.ID, strings.TrimSpace(child.Result) != "")
		}
		t.Fatalf("expected one read-only review; got %d", len(task.Children))
	}
	for _, p := range []string{dirty, staged, untracked} {
		if !slices.Contains(task.Protected, filepath.Join(root, p)) {
			t.Fatalf("missing initial protection for %s", p)
		}
	}
	if !bytes.Equal(oldIndex, git("diff", "--cached", "--binary")) || !bytes.Equal(oldWorking, git("diff", "--binary", "--", dirty)) || string(read(staged)) != "user's staged draft\n" || string(read(untracked)) != "user's untracked draft\n" {
		t.Fatal("preexisting staged, unstaged, or untracked changes were not preserved")
	}
	if got := strings.Fields(string(git("ls-files", "--others", "--exclude-standard"))); !slices.Equal(got, []string{untracked}) {
		t.Fatalf("unexpected untracked paths: %q", got)
	}
	changed := strings.Fields(string(git("diff", "--name-only", "HEAD")))
	want := append(slices.Clone(complexPaths), dirty, staged)
	slices.Sort(want)
	if !slices.Equal(changed, want) {
		t.Fatalf("unexpected touched paths: %q", changed)
	}
	for p, original := range fixture {
		if p != dirty && p != staged && !slices.Contains(complexPaths, p) && string(read(p)) != original {
			t.Fatalf("unrelated file changed: %s", p)
		}
	}
	write("hidden_contract_test.go", complexHiddenContract)
	cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "./...")
	cmd.Dir = root
	if _, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("independent Go contract test failed (%T)", err)
	}
}

func TestComplexCodingRegression(t *testing.T) {
	readFile := func(id, path string) map[string]any {
		return taskCall(id, "read_file", fmt.Sprintf(`{"path":%q}`, path))
	}
	batch := taskCall("batch", "multi_file_edit", `{"apply":true,"files":[
 {"path":"internal/policy/rule.go","edits":[{"old":"interface { Evaluate(count int) int }","new":"interface { Evaluate(count, floor int) int }"},{"old":"(f Fixed) Evaluate(count int) int { return count + f.Adjustment }","new":"(f Fixed) Evaluate(count, floor int) int { return max(count + f.Adjustment, floor) }"}]},
 {"path":"internal/checkout/total.go","edits":[{"old":"r.Evaluate(count)","new":"r.Evaluate(count, 0)"}]},
 {"path":"internal/returns/credit.go","edits":[{"old":"r.Evaluate(count)","new":"r.Evaluate(count, 10)"}]}
 ]}`)
	var counter atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		var req struct{ Messages []provider.Message }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		last := req.Messages[len(req.Messages)-1].Content
		var output string
		switch counter.Add(1) {
		case 1:
			output = encodeToolCalls(runCommandCall(0, "before", fixtureCheck))
		case 2:
			output = encodeToolCalls(readFile("read-dirty", "internal/audit/pending.txt"))
		case 3:
			output = encodeToolCalls(taskCall("edit-dirty", "edit_file", `{"path":"internal/audit/pending.txt","old":"user's unstaged draft","new":"do not apply"}`))
		case 4:
			if !strings.Contains(last, "existing workspace change is protected") {
				t.Error("existing dirty file was not rejected by protection")
			}
			a, b, c := readFile("read-policy", complexPaths[1]), readFile("read-checkout", complexPaths[0]), readFile("read-credit", complexPaths[2])
			b["index"], c["index"] = 1, 2
			output = encodeToolCalls(a, b, c)
		case 5:
			output = encodeToolCalls(batch)
		case 6:
			output = encodeToolCalls(taskCall("review", "delegate_readonly", `{"purpose":"review","path":"internal","question":"Review the policy and caller floor values."}`))
		case 7:
			output = encodeToolCalls(readFile("child-source", "policy/rule.go"))
		case 8:
			if !strings.Contains(last, "max(count + f.Adjustment, floor)") {
				t.Error("child did not see the applied edit")
			}
			output = encodeStop("Verified the changed policy uses the floor.")
		case 9:
			if !strings.Contains(last, "Verified the changed policy") {
				t.Error("parent did not receive the review")
			}
			output = encodeToolCalls(runCommandCall(0, "after", fixtureFinalCheck))
		default:
			output = encodeStop("The tests ran after the edit and passed.")
		}
		fmt.Fprint(w, output)
	}))
	defer server.Close()
	runComplexCodingCase(t, provider.Client{BaseURL: server.URL, Model: "offline-mock"})
}

func pureComplexSource(path string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
	if err != nil {
		return false
	}
	for _, i := range f.Imports {
		if i.Path.Value != `"fixture/internal/policy"` {
			return false
		}
	}
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:") || strings.HasPrefix(c.Text, "//line ") || strings.HasPrefix(c.Text, "/*line ") {
				return false
			}
		}
	}
	ok := true
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.Name == "init" || d.Body == nil {
				ok = false
			}
		case *ast.GenDecl:
			if d.Tok == token.VAR {
				ok = false
			}
		}
	}
	return ok
}
