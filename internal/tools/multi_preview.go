package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const maxPreviewFiles = 8

type fileEdits struct {
	Path  string     `json:"path"`
	Edits []textEdit `json:"edits"`
}

// previewFiles is deliberately separate from the edit executor: it has no
// write path or approvals and returns no partially checked preview on error.
func (w *Workspace) previewFiles(ctx context.Context, root string, files []fileEdits) string {
	if w == nil || len(files) == 0 || len(files) > maxPreviewFiles {
		return fmt.Sprintf("Error: preview requires 1 to %d previously read files", maxPreviewFiles)
	}
	fsroot, err := os.OpenRoot(root)
	if err != nil {
		return "Error: workspace: " + err.Error()
	}
	defer fsroot.Close()
	w.mu.Lock()
	defer w.mu.Unlock()

	var preview strings.Builder
	seen := make([]os.FileInfo, 0, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return "Error: " + err.Error()
		}
		if file.Path == "" {
			return "Error: file path is required"
		}
		resolved, err := workspacePath(root, file.Path)
		if err != nil {
			return fmt.Sprintf("Error: %q: %v", file.Path, err)
		}
		original, info, err := readFile(fsroot, root, resolved)
		if err != nil {
			return fmt.Sprintf("Error: %q: %v", file.Path, err)
		}
		for _, previous := range seen {
			if os.SameFile(previous, info) {
				return fmt.Sprintf("Error: %q: file is listed more than once", file.Path)
			}
		}
		seen = append(seen, info)
		before, read := w.snapshots[resolved]
		if !read || !before.matches(snapshot(original, info)) {
			return fmt.Sprintf("Error: %q: file was not read or changed; read it again", file.Path)
		}
		if !utf8.Valid(original) {
			return fmt.Sprintf("Error: %q: file is not UTF-8", file.Path)
		}
		updated, diff, err := prepareEdits(original, file.Edits, false, true)
		if err != nil {
			return fmt.Sprintf("Error: %q: %v", file.Path, err)
		}
		if len(updated) > maxFile {
			return fmt.Sprintf("Error: %q: edited file exceeds size limit", file.Path)
		}
		oldNewlines, newNewlines := newlineKinds(original), newlineKinds(updated)
		if newNewlines != 0 && (newNewlines&(newNewlines-1) != 0 || (oldNewlines != 0 && oldNewlines != newNewlines)) {
			return fmt.Sprintf("Error: %q: edit would change or mix newline styles", file.Path)
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil {
			return fmt.Sprintf("Error: %q: unable to display workspace-relative path", file.Path)
		}
		fmt.Fprintf(&preview, "\nFile %q\n%s", filepath.ToSlash(rel), diff)
		if preview.Len() > maxOutput/2 {
			return "Error: preview exceeds 32 KiB; split the request"
		}
	}
	return "Preview only. No files changed. Later edits must recheck the files.\n" + preview.String()
}
