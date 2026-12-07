package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kero/internal/provider"
)

func TestBatchEditIsSingleApprovalAndWrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	const source = "alpha\nbeta\ngamma\n"
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	w := new(Workspace)
	call := func(name, args string, confirm func(string) bool) string {
		return w.Execute(context.Background(), root, "ask", provider.ToolCall{
			Function: provider.FunctionCall{Name: name, Arguments: args},
		}, confirm)
	}
	call("read_file", `{"path":"a.txt"}`, nil)
	const valid = `{"path":"a.txt","edits":[{"old":"gamma","new":"three"},{"old":"alpha","new":"one"}]}`
	for _, args := range []string{
		`{"path":"a.txt","edits":[{"old":"alpha","new":"one"},{"old":"missing","new":"two"}]}`,
		`{"path":"a.txt","edits":[{"old":"alpha","new":"one"},{"old":"alpha\nbeta","new":"two"}]}`,
	} {
		if result := call("edit_file_batch", args, func(string) bool {
			t.Fatal("invalid batch should not reach approval")
			return true
		}); !strings.HasPrefix(result, "Error:") {
			t.Fatal(result)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != source {
			t.Fatalf("conflicting batch changed file: %q, %v", got, err)
		}
	}
	approvals := 0
	result := call("edit_file_batch", valid, func(preview string) bool {
		approvals++
		for _, line := range []string{"-alpha", "+one", "-gamma", "+three"} {
			if !strings.Contains(preview, line) {
				t.Errorf("approval missing %s: %s", line, preview)
			}
		}
		return true
	})
	if approvals != 1 || !strings.HasPrefix(result, "Edit applied.") {
		t.Fatalf("got approvals=%d, result=%s", approvals, result)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "one\nbeta\nthree\n" {
		t.Fatalf("bad final file: %q, %v", got, err)
	}
}
