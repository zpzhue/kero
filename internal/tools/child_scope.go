package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kero/internal/provider"
)

// ReadScope resolves a child directory under the parent workspace. The bounded
// readers keep using os.Root; this does not expose a subprocess to the child.
func ReadScope(parent, requested string) (string, error) {
	root, err := filepath.Abs(parent)
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if !safeChildPath(requested) {
		return "", fmt.Errorf("hidden or unsafe scope")
	}
	scope, err := workspacePath(root, requested)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, scope)
	if err != nil || !safeChildPath(rel) {
		return "", fmt.Errorf("hidden or unsafe scope")
	}
	info, err := os.Stat(scope)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("child scope must be a workspace directory")
	}
	return scope, nil
}

func safeChildPath(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(path)), "/") {
		if part == ".." || (part != "." && strings.HasPrefix(part, ".")) {
			return false
		}
	}
	return true
}

// ExecuteChildRead is a deny-by-default tool boundary independent of model
// behavior. It takes no approval callback and has no shell or write dispatch.
func ExecuteChildRead(ctx context.Context, root string, call provider.ToolCall) string {
	return (&Workspace{child: true}).executeChildRead(ctx, root, call)
}

func (w *Workspace) executeChildRead(ctx context.Context, root string, call provider.ToolCall) string {
	switch call.Function.Name {
	case "read_file", "search", "find_go_symbol":
	default:
		return "Error: tool is not available to read-only subagents"
	}
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil || !safeChildPath(args.Path) {
		return "Error: invalid or hidden read path"
	}
	target, err := workspacePath(root, args.Path)
	if err != nil {
		return "Error: read path is outside or unavailable in child scope"
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || !safeChildPath(rel) {
		return "Error: hidden read path"
	}
	return w.Execute(ctx, root, "plan", call, nil)
}
