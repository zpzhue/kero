package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

// TestLiveCodingLoop requires an explicitly configured OpenAI-compatible model.
func TestLiveCodingLoop(t *testing.T) {
	url, model := os.Getenv("KERO_E2E_BASE_URL"), os.Getenv("KERO_E2E_MODEL")
	if url == "" || model == "" { t.Skip("set KERO_E2E_BASE_URL and KERO_E2E_MODEL to run against a real model") }
	root := t.TempDir()
	config := t.TempDir()
	t.Setenv("APPDATA", config)
	t.Setenv("XDG_CONFIG_HOME", config)
	fixtures := map[string]string{
		"go.mod": "module fixture\n\ngo 1.24\n",
		"calc.go": "package fixture\n\nfunc Total(a, b int) int { return a - b }\n",
		"label.go": "package fixture\n\nimport \"fmt\"\n\nfunc Label(a, b int) string { return fmt.Sprint(Total(a, b) - 1) }\n",
		"calc_test.go": "package fixture\n\nimport \"testing\"\n\nfunc TestTotal(t *testing.T) { if Total(2, 3) != 5 { t.Fatal(\"wrong total\") }; if Label(2, 3) != \"5\" { t.Fatal(\"wrong label\") } }\n",
	}
	for name, data := range fixtures {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil { t.Fatal(err) }
	}
	s, messages, err := session.Open("", root)
	if err != nil { t.Fatal(err) }
	defer s.Close()
	runner := Runner{Session:s, Workspace:new(tools.Workspace), Root:root, Permission:"auto", Client:provider.Client{BaseURL:url, Model:model, APIKey:os.Getenv("KERO_E2E_API_KEY")}, Window:32768, Messages:messages}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	err = runner.Send(ctx, "Run go test ./... first and observe the failure. Locate and fix both source files so Total adds and Label returns the total. Run go test ./... again. Report the actual tests and their results.", nil, nil)
	if err != nil { t.Fatal(err) }
	var failed, passed, edited bool
	for i, msg := range runner.Messages {
		if msg.Role != "assistant" { continue }
		for _, call := range msg.ToolCalls {
			if call.Function.Name == "edit_file" { edited = true }
			if call.Function.Name != "run_command" || !strings.Contains(call.Function.Arguments, "go test") { continue }
			for _, result := range runner.Messages[i+1:] {
				if result.Role == "tool" && result.ToolCallID == call.ID {
					if strings.Contains(result.Content, "Error:") { failed = true } else if failed && edited { passed = true }
					break
				}
			}
		}
	}
	if !failed || !passed { t.Fatalf("model did not demonstrate failing then passing tests after edits: failed=%v passed=%v", failed, passed) }
	last := runner.Messages[len(runner.Messages)-1]
	if last.Role != "assistant" || !strings.Contains(strings.ToLower(last.Content), "test") { t.Fatal("model did not report verification") }
	cmd := exec.CommandContext(ctx, "go", "test", "./...")
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil { t.Fatalf("independent test failed: %v\n%s", err, output) }
}
