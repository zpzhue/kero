package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kero/internal/provider"
)

func TestPreviewMultiFileRejectsStaleFilesWithoutWriting(t *testing.T) {
	root := t.TempDir()
	w := new(Workspace)
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
		tool := provider.ToolCall{Function: provider.FunctionCall{Name: "read_file", Arguments: fmt.Sprintf(`{"path":%q}`, name)}}
		w.Execute(context.Background(), root, "ask", tool, nil)
	}
	preview := provider.ToolCall{Function: provider.FunctionCall{Name: "preview_multi_file_edit",
		Arguments: `{"files":[{"path":"a.txt","edits":[{"old":"before","new":"after A"}]},{"path":"b.txt","edits":[{"old":"before","new":"after B"}]}]}`,
	}}
	out := w.Execute(context.Background(), root, "ask", preview, nil)
	if !strings.Contains(out, "No files changed") || !strings.Contains(out, "+after A") || !strings.Contains(out, "+after B") {
		t.Fatalf("invalid preview: %s", out)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != "before" {
			t.Fatalf("%s changed: %q, %v", name, got, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("external change"), 0600); err != nil {
		t.Fatal(err)
	}
	out = w.Execute(context.Background(), root, "ask", preview, nil)
	if !strings.Contains(out, "b.txt") || !strings.Contains(out, "changed") || strings.Contains(out, "+after A") {
		t.Fatalf("stale file did not block preview: %s", out)
	}
}
