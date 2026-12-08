package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoCodeWorkflow(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "go.mod", "module fixture.test/workflow\n\ngo 1.20\n")
	writeFixture(t, root, "api.go", "package workflow\nfunc Name() string { return \"old\" }\n")
	writeFixture(t, root, "app.go", "package workflow\nfunc Use() string { return Name() }\n")
	writeFixture(t, root, "app_test.go", "package workflow\nimport \"testing\"\nfunc TestUse(t *testing.T) { if Use() != \"new\" { t.Fatal(Name()) } }\n")
	writeFixture(t, root, ".gitignore", "ignored.go\n")
	writeFixture(t, root, "ignored.go", "package workflow\nvar Name = 0\n")
	ctx := context.Background()
	var w Workspace
	result := w.Execute(ctx, root, "plan", testCall("find_go_symbol", `{"symbol":"Name"}`), nil)
	for _, want := range []string{`"api.go":2`, `"app.go":2`, `"app_test.go":3`, "not type identity"} {
		if !strings.Contains(result, want) {
			t.Fatalf("missing %s: %s", want, result)
		}
	}
	if strings.Contains(result, "ignored.go") {
		t.Fatal("listed ignored file")
	}
	if err := os.Remove(filepath.Join(root, "ignored.go")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"api.go", "app.go"} {
		w.Execute(ctx, root, "plan", testCall("read_file", `{"path":"`+path+`"}`), nil)
	}
	call := testCall("multi_file_edit", `{"apply":true,"files":[{"path":"api.go","edits":[{"old":"return \"old\"","new":"return \"new\""}]},{"path":"app.go","edits":[{"old":"return Name()","new":"return (Name())"}]}]}`)
	if got := w.Execute(ctx, root, "plan", call, nil); !strings.Contains(got, "unavailable") {
		t.Fatalf("plan allowed edits: %s", got)
	}
	approved := 0
	result = w.Execute(ctx, root, "ask", call, func(prompt string) bool {
		approved++
		return strings.Contains(prompt, "api.go") && strings.Contains(prompt, "app.go")
	})
	if approved != 1 || !strings.HasPrefix(result, "Edit applied.") {
		t.Fatalf("approval=%d: %s", approved, result)
	}
	result, outcome := w.ExecuteObserved(ctx, root, "auto", testCall("run_command", `{"command":"go test ./..."}`), nil, nil)
	if outcome.State != CommandPassed {
		t.Fatalf("checks did not pass: %s, %s", outcome.Label(), result)
	}
}

func TestMultiEditRejectsChangesAfterApproval(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"a.txt", "b.txt"} {
		writeFixture(t, root, path, "old")
	}
	var w Workspace
	ctx := context.Background()
	for _, path := range []string{"a.txt", "b.txt"} {
		w.Execute(ctx, root, "plan", testCall("read_file", `{"path":"`+path+`"}`), nil)
	}
	result := w.Execute(ctx, root, "ask", testCall("multi_file_edit", `{"apply":true,"files":[{"path":"a.txt","edits":[{"old":"old","new":"new"}]},{"path":"b.txt","edits":[{"old":"old","new":"new"}]}]}`), func(string) bool {
		if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("human change"), 0600); err != nil {
			t.Fatal(err)
		}
		return true
	})
	if !strings.Contains(result, "no files applied") {
		t.Fatal(result)
	}
	for path, want := range map[string]string{"a.txt": "old", "b.txt": "human change"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || string(data) != want {
			t.Fatalf("%s=%q (%v)", path, data, err)
		}
	}
}

func TestProtectedPathCannotBeEdited(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "change.txt", "human")
	var w Workspace
	ctx := context.Background()
	w.ProtectPaths([]string{filepath.Join(root, "change.txt")})
	w.Execute(ctx, root, "plan", testCall("read_file", `{"path":"change.txt"}`), nil)
	for _, call := range []struct{ name, args string }{
		{"edit_file", `{"path":"change.txt","old":"human","new":"agent"}`},
		{"multi_file_edit", `{"apply":true,"files":[{"path":"change.txt","edits":[{"old":"human","new":"agent"}]}]}`},
	} {
		if got := w.Execute(ctx, root, "auto", testCall(call.name, call.args), nil); !strings.Contains(got, "protected") {
			t.Fatalf("protected file editable: %s", got)
		}
	}
}
