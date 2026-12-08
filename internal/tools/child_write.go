package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"kero/internal/provider"
	"kero/internal/worktree"
)

// ChildWriter owns file snapshots for one explicitly scoped, isolated child.
type ChildWriter struct {
	root string
	w    Workspace
}

func NewChildWriter(d worktree.Delivery) (*ChildWriter, error) {
	root, err := filepath.EvalSymlinks(d.Root)
	if err != nil {
		return nil, err
	}
	c := &ChildWriter{root: root, w: Workspace{child: true, allowedWrites: make(map[string]struct{}, len(d.Files))}}
	for _, name := range d.Files {
		if _, err := worktree.DeliveryPath(name); err != nil {
			return nil, err
		}
		path := filepath.Join(root, filepath.FromSlash(name))
		c.w.allowedWrites[protectionKey(path)] = struct{}{}
	}
	return c, nil
}

func (w *Workspace) writeAllowed(path string) bool {
	if w == nil || w.allowedWrites == nil {
		return true
	}
	if _, ok := w.allowedWrites[protectionKey(path)]; !ok {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}

func ChildWriterDefinitions() []provider.Tool {
	var d []provider.Tool
	for _, def := range Definitions() {
		switch def.Function.Name {
		case "read_file", "search", "find_go_symbol", "edit_file", "edit_file_batch", "multi_file_edit":
			d = append(d, def)
		}
	}
	return d
}

func (c *ChildWriter) Execute(ctx context.Context, call provider.ToolCall) string {
	switch call.Function.Name {
	case "read_file", "search", "find_go_symbol":
		return c.w.executeChildRead(ctx, c.root, call)
	case "edit_file", "edit_file_batch", "multi_file_edit":
		var args arguments
		if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
			return "Error: invalid write arguments"
		}
		paths := []string{args.Path}
		if call.Function.Name == "multi_file_edit" {
			paths = nil
			for _, f := range args.Files {
				paths = append(paths, f.Path)
			}
		}
		for _, name := range paths {
			if _, err := worktree.DeliveryPath(name); err != nil {
				return "Error: write path is not an authorized relative path"
			}
			expected := filepath.Join(c.root, filepath.FromSlash(name))
			resolved, err := workspacePath(c.root, name)
			if err != nil || resolved != expected || !c.w.writeAllowed(expected) {
				return "Error: write outside the exact file grant is not permitted"
			}
		}
		return c.w.Execute(ctx, c.root, "auto", call, nil)
	default:
		return "Error: tool is not available to a writing subagent"
	}
}
