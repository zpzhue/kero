package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kero/internal/provider"
)

func TestPlanModeBlocksWritesAndCommandsBeforeApproval(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	w := new(Workspace)
	call := func(name, args string) string {
		return w.Execute(context.Background(), root, "plan", provider.ToolCall{
			Function: provider.FunctionCall{Name: name, Arguments: args},
		}, func(string) bool {
			t.Fatal("plan mode should not ask for approval")
			return true
		})
	}
	if got := call("read_file", `{"path":"note.txt"}`); !strings.Contains(got, "unchanged") {
		t.Fatalf("read-only tool failed: %s", got)
	}
	for _, input := range []struct{ name, args string }{
		{"edit_file", `{"path":"note.txt","old":"unchanged","new":"modified"}`},
		{"run_command", `{"command":"echo changed > note.txt"}`},
	} {
		if got := call(input.name, input.args); !strings.Contains(got, "read-only plan mode") {
			t.Fatalf("%s not blocked: %s", input.name, got)
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "note.txt")); err != nil || string(data) != "unchanged" {
		t.Fatalf("file changed: %q, %v", data, err)
	}
	if got := DefinitionsForMode("plan"); len(got) != 4 {
		t.Fatalf("unexpected plan definitions: %+v", got)
	} else {
		for _, d := range got {
			if !planAllows(d.Function.Name) {
				t.Fatalf("mutating tool advertised: %s", d.Function.Name)
			}
		}
	}
}
