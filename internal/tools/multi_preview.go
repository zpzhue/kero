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

type plannedFile struct {
	requested, resolved, rel string
	before                   fileSnapshot
	original                 []byte
	updated                  []byte
}

type fileEdits struct {
	Path  string     `json:"path"`
	Edits []textEdit `json:"edits"`
}

// multiEdit uses the same preflight for read-only previews and applied edits.
// The existing approval is the only approval. Each published file is atomic
// individually; if a later file fails, the result identifies the partial edit.
func (w *Workspace) multiEdit(ctx context.Context, root string, files []fileEdits, apply bool, mode string, confirm func(ApprovalRequest) bool) string {
	if w == nil || len(files) == 0 || len(files) > maxPreviewFiles {
		return fmt.Sprintf("Error: requires 1 to %d previously read files", maxPreviewFiles)
	}
	fsroot, err := os.OpenRoot(root)
	if err != nil {
		return "Error: workspace: " + err.Error()
	}
	defer fsroot.Close()
	w.mu.Lock()
	plan, preview, err := w.prepareMulti(ctx, fsroot, root, files)
	w.mu.Unlock()
	if err != nil {
		return "Error: " + err.Error()
	}
	if !apply {
		return "Preview only. No files changed. Later edits must recheck the files.\n" + preview
	}
	for _, file := range plan {
		if !w.writeAllowed(file.resolved) {
			return "Error: path is not an existing authorized file"
		}
		if w.pathProtected(file.resolved) {
			return fmt.Sprintf("Error: %q is protected by an existing workspace change", filepath.ToSlash(file.rel))
		}
	}
	if mode == "ask" && (confirm == nil || !confirm(ApprovalRequest{Prompt: "Apply edits to multiple files?\n" + preview})) {
		return "Error: multi-file edit denied"
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	for _, f := range plan {
		if err := ctx.Err(); err != nil {
			return "Error: " + err.Error()
		}
		resolved, resolveErr := workspacePath(root, f.requested)
		current, info, readErr := readFile(fsroot, root, f.resolved)
		if resolveErr != nil || resolved != f.resolved || readErr != nil || !f.before.matches(snapshot(current, info)) {
			return fmt.Sprintf("Error: %q changed after preview; no files applied", filepath.ToSlash(f.rel))
		}
	}
	var applied []string
	for i, f := range plan {
		after, err := replaceFile(ctx, fsroot, root, f.resolved, f.rel, f.before, f.updated)
		if err != nil {
			var remaining []string
			for _, later := range plan[i:] {
				remaining = append(remaining, fmt.Sprintf("%q", filepath.ToSlash(later.rel)))
			}
			return fmt.Sprintf("Error: multi-file edit stopped: %v\nApplied: %s\nNot applied: %s", err, strings.Join(applied, ", "), strings.Join(remaining, ", "))
		}
		w.snapshots[f.resolved] = after
		w.observeChange(f.rel, f.original, f.updated)
		applied = append(applied, fmt.Sprintf("%q", filepath.ToSlash(f.rel)))
	}
	return "Edit applied.\nApplied: " + strings.Join(applied, ", ") + "\n" + preview
}

func (w *Workspace) prepareMulti(ctx context.Context, fsroot *os.Root, root string, files []fileEdits) ([]plannedFile, string, error) {
	var preview strings.Builder
	var plan []plannedFile
	seen := make([]os.FileInfo, 0, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if file.Path == "" {
			return nil, "", fmt.Errorf("file path is required")
		}
		resolved, err := workspacePath(root, file.Path)
		if err != nil {
			return nil, "", fmt.Errorf("%q: %w", file.Path, err)
		}
		original, info, err := readFile(fsroot, root, resolved)
		if err != nil {
			return nil, "", fmt.Errorf("%q: %w", file.Path, err)
		}
		for _, previous := range seen {
			if os.SameFile(previous, info) {
				return nil, "", fmt.Errorf("%q: file is listed more than once", file.Path)
			}
		}
		seen = append(seen, info)
		before, read := w.snapshots[resolved]
		if !read || !before.matches(snapshot(original, info)) {
			return nil, "", fmt.Errorf("%q: file was not read or changed; read it again", file.Path)
		}
		if !utf8.Valid(original) {
			return nil, "", fmt.Errorf("%q: file is not UTF-8", file.Path)
		}
		updated, diff, err := prepareEdits(original, file.Edits, false, true)
		if err != nil {
			return nil, "", fmt.Errorf("%q: %w", file.Path, err)
		}
		if len(updated) > maxFile {
			return nil, "", fmt.Errorf("%q: edited file exceeds size limit", file.Path)
		}
		oldNewlines, newNewlines := newlineKinds(original), newlineKinds(updated)
		if newNewlines != 0 && (newNewlines&(newNewlines-1) != 0 || (oldNewlines != 0 && oldNewlines != newNewlines)) {
			return nil, "", fmt.Errorf("%q: edit would change or mix newline styles", file.Path)
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil {
			return nil, "", err
		}
		plan = append(plan, plannedFile{requested: file.Path, resolved: resolved, rel: rel, before: before, original: original, updated: updated})
		fmt.Fprintf(&preview, "\nFile %q\n%s", filepath.ToSlash(rel), diff)
		if preview.Len() > maxOutput/2 {
			return nil, "", fmt.Errorf("preview exceeds 32 KiB; split the request")
		}
	}
	return plan, preview.String(), nil
}
