package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestScopedApprovalUsesValidatedCommandAndFile(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "existing.txt", "old\n")
	var w Workspace
	ctx := context.Background()
	w.Execute(ctx, root, "ask", testCall("read_file", `{"path":"existing.txt"}`), nil)
	for _, tc := range []struct{ name, args, operation, target string }{
		{"run_command", `{"command":"echo exact  "}`, "run_command", "echo exact  "},
		{"edit_file", `{"path":"sub/../existing.txt","old":"old","new":"new"}`, "edit_file", "existing.txt"},
		{"edit_file", `{"path":"new.txt","old":"","new":"hello"}`, "create_file", "new.txt"},
		{"edit_file_batch", `{"path":"existing.txt","edits":[{"old":"old","new":"new"}]}`, "edit_file_batch", "existing.txt"},
	} {
		got := ApprovalScope{}
		call := testCall(tc.name, tc.args)
		result, _ := w.ExecuteWithApproval(ctx, root, "ask", call, func(req ApprovalRequest) bool {
			got = req.Scope
			if !strings.Contains(req.Prompt, tc.target) {
				t.Errorf("prompt omitted scoped target: %q", req.Prompt)
			}
			return false
		}, nil)
		if got != (ApprovalScope{Operation: tc.operation, Root: root, Target: tc.target}) || !strings.Contains(result, "denied") {
			t.Fatalf("%s: scope = %#v, result = %s", tc.operation, got, result)
		}
		result, _ = w.ExecuteWithApproval(ctx, root, "plan", call, func(ApprovalRequest) bool {
			t.Error("plan mode must not consult approval grants")
			return true
		}, nil)
		if !strings.Contains(result, "read-only plan mode") {
			t.Fatalf("plan mode did not block %s: %s", tc.operation, result)
		}
	}
}
