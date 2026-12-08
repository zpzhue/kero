package tools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kero/internal/provider"
	"kero/internal/worktree"
)

const maxOutput = 64 * 1024
const maxFile = 4 * 1024 * 1024

// Definitions returns the tools available to the model.
func Definitions() []provider.Tool {
	definition := func(name, description string, properties map[string]any, required ...string) provider.Tool {
		return provider.Tool{Type: "function", Function: provider.ToolDefinition{Name: name, Description: description, Parameters: map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}}
	}
	str := func(description string) any { return map[string]any{"type": "string", "description": description} }
	editItems := map[string]any{"type": "array", "minItems": 1, "maxItems": maxBatchEdits, "items": map[string]any{
		"type": "object", "properties": map[string]any{"old": str("Unique non-empty original text."), "new": str("Replacement text.")},
		"required": []string{"old", "new"}, "additionalProperties": false,
	}}
	commandDescription := "Run a shell command with the workspace as its working directory. The result reports the shell's exit status; shell operators and pipelines determine which command's status is returned."
	if runtime.GOOS == "windows" {
		commandDescription += ` The shell is cmd.exe /C, not PowerShell or a POSIX shell. Use cmd syntax; for environment variables use set "NAME=value" so spaces before & do not become part of the value. Use && or explicit error checks when later commands depend on success; a pipeline or later command can hide an earlier failure.`
	} else {
		commandDescription += " The shell is /bin/sh -c; use POSIX shell syntax. Use && or explicit error checks when later commands depend on success; a pipeline or later command can hide an earlier failure."
	}
	return []provider.Tool{
		definition("list_files", "List files and directories under a workspace path, recursively.", map[string]any{"path": str("Workspace-relative directory; defaults to the workspace root.")}),
		definition("read_file", "Read a UTF-8 text file in the workspace, optionally selecting an inclusive line range.", map[string]any{
			"path":       str("Workspace-relative file path."),
			"start_line": map[string]any{"type": "integer", "minimum": 1, "description": "First line to read, counting from 1. Defaults to 1."},
			"end_line":   map[string]any{"type": "integer", "minimum": 1, "description": "Last line to read, counting from 1. Defaults to the end of the file."},
		}, "path"),
		definition("search", "Search workspace files line by line, skipping .git and paths excluded by .gitignore.", map[string]any{
			"path":   str("Workspace-relative file or directory; defaults to the workspace root."),
			"query":  str("Case-sensitive literal text or a Go regular expression."),
			"regexp": map[string]any{"type": "boolean", "description": "Treat query as a Go regular expression. Defaults to false."},
		}, "query"),
		definition("find_go_symbol", "Find Go declarations, reference candidates, and related tests via the Go parser. Matches identifiers by spelling, not resolved type. No process runs. Use when tracing an interface or its callers; fall back to search for other languages.", map[string]any{"path": str("Workspace-relative path; defaults to root."), "symbol": str("Go identifier to find.")}, "symbol"),
		definition("go_semantic", "Use installed gopls for semantic Go definitions, references, or file diagnostics. In Ask/Workspace mode this local process requires approval. If gopls is missing, navigation can fall back to same-spelling candidates. Coordinates are 1-based UTF-8 byte columns.", map[string]any{
			"operation": map[string]any{"type": "string", "enum": []string{"definition", "references", "check"}},
			"path":      str("Exact workspace-relative .go file."),
			"line":      map[string]any{"type": "integer", "minimum": 1}, "column": map[string]any{"type": "integer", "minimum": 1},
		}, "operation", "path"),
		definition("edit_file", "Replace one unique exact occurrence in a workspace file after reading it with read_file, or create a new file using empty old text.", map[string]any{"path": str("Workspace-relative file path."), "old": str("Exact existing text, or empty to create a new file."), "new": str("Replacement text.")}, "path", "old", "new"),
		definition("edit_file_batch", "Apply several non-overlapping exact replacements to one existing file in a single write. Read the file first; all old strings match the original file.", map[string]any{
			"path":  str("Workspace-relative file path."),
			"edits": editItems,
		}, "path", "edits"),
		definition("multi_file_edit", "Check edits across previously read files. Preview by default; apply=true uses normal edit permissions and one approval in ask mode.", map[string]any{
			"apply": map[string]any{"type": "boolean", "description": "Apply edits; defaults to false."},
			"files": map[string]any{"type": "array", "minItems": 1, "maxItems": maxPreviewFiles, "items": map[string]any{
				"type": "object", "properties": map[string]any{"path": str("Workspace-relative file path."), "edits": editItems},
				"required": []string{"path", "edits"}, "additionalProperties": false,
			}},
		}, "files"),
		definition("run_command", commandDescription, map[string]any{"command": str("Shell command to run.")}, "command"),
	}
}

// DefinitionsForMode omits mutating tools from the model's read-only toolset.
func DefinitionsForMode(mode string) []provider.Tool {
	definitions := Definitions()
	if mode != "plan" {
		return definitions
	}
	allowed := definitions[:0]
	for _, d := range definitions {
		if planAllows(d.Function.Name) {
			allowed = append(allowed, d)
		}
	}
	return allowed
}

// DefinitionsForWorkspace avoids advertising Go process tooling in non-Go workspaces.
func DefinitionsForWorkspace(mode, root string) []provider.Tool {
	defs := DefinitionsForMode(mode)
	for _, name := range []string{"go.mod", "go.work"} {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
			return defs
		}
	}
	return withoutSemantic(defs)
}

func withoutSemantic(defs []provider.Tool) []provider.Tool {
	out := defs[:0]
	for _, d := range defs {
		if d.Function.Name != "go_semantic" {
			out = append(out, d)
		}
	}
	return out
}

func planAllows(name string) bool {
	switch name {
	case "list_files", "read_file", "search", "find_go_symbol":
		return true
	default:
		return false
	}
}

type arguments struct {
	Path      string      `json:"path"`
	Symbol    string      `json:"symbol"`
	Query     string      `json:"query"`
	Files     []fileEdits `json:"files"`
	Edits     []textEdit  `json:"edits"`
	Old       *string     `json:"old"`
	New       *string     `json:"new"`
	Command   string      `json:"command"`
	StartLine *int        `json:"start_line"`
	EndLine   *int        `json:"end_line"`
	Regexp    bool        `json:"regexp"`
	Apply     bool        `json:"apply"`
	Operation string      `json:"operation"`
	Line      int         `json:"line"`
	Column    int         `json:"column"`
}

// Workspace retains file snapshots for one session. Its zero value is ready to use.
type Workspace struct {
	mu             sync.Mutex
	snapshots      map[string]fileSnapshot
	protected      map[string]struct{}
	child          bool
	allowedWrites  map[string]struct{}
	changeObserver func(worktree.Change)
}

// ProtectPaths configures paths native editors must not overwrite.
func (w *Workspace) ProtectPaths(paths []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.protected = make(map[string]struct{}, len(paths))
	for _, p := range paths {
		w.protected[protectionKey(p)] = struct{}{}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			w.protected[protectionKey(resolved)] = struct{}{}
		}
	}
}

func protectionKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}
func (w *Workspace) pathProtected(path string) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.protected[protectionKey(path)]
	return ok
}

// ApprovalScope identifies exactly what a session grant covers. The target
// is the original shell text, or the resolved workspace-relative file path.
type ApprovalScope struct {
	Operation string
	Root      string
	Target    string
}

// ApprovalRequest is constructed by the executor after validating arguments.
type ApprovalRequest struct {
	Prompt string
	Scope  ApprovalScope
}

func promptOnly(confirm func(string) bool) func(ApprovalRequest) bool {
	if confirm == nil {
		return nil
	}
	return func(req ApprovalRequest) bool { return confirm(req.Prompt) }
}

// Execute runs a tool call using the current file contents for a standalone edit.
// Use Workspace.Execute to require a prior read and detect changes across calls.
func Execute(ctx context.Context, root, mode string, call provider.ToolCall, confirm func(string) bool) string {
	return (*Workspace)(nil).execute(ctx, root, mode, call, promptOnly(confirm), nil, nil)
}

// Execute runs a tool call with this session's file snapshots. Ask mode confirms
// edits and commands, workspace mode confirms commands, and auto confirms neither.
func (w *Workspace) Execute(ctx context.Context, root, mode string, call provider.ToolCall, confirm func(string) bool) string {
	return w.execute(ctx, root, mode, call, promptOnly(confirm), nil, nil)
}

// ExecuteStreaming delivers command output as it arrives, in addition to the bounded result.
func (w *Workspace) ExecuteStreaming(ctx context.Context, root, mode string, call provider.ToolCall, confirm func(string) bool, output func(string)) string {
	return w.execute(ctx, root, mode, call, promptOnly(confirm), output, nil)
}

// ExecuteObserved preserves ordinary tool output and separately records command execution state.
func (w *Workspace) ExecuteObserved(ctx context.Context, root, mode string, call provider.ToolCall, confirm func(string) bool, output func(string)) (string, CommandOutcome) {
	return w.ExecuteWithApproval(ctx, root, mode, call, promptOnly(confirm), output)
}

// ExecuteWithApproval supplies a structured scope alongside each approval prompt.
func (w *Workspace) ExecuteWithApproval(ctx context.Context, root, mode string, call provider.ToolCall, confirm func(ApprovalRequest) bool, output func(string)) (string, CommandOutcome) {
	var outcome CommandOutcome
	if call.Function.Name == "run_command" {
		outcome.State = CommandNotRun
	}
	text := w.execute(ctx, root, mode, call, confirm, output, &outcome)
	return text, outcome
}

func (w *Workspace) execute(ctx context.Context, root, mode string, call provider.ToolCall, confirm func(ApprovalRequest) bool, output func(string), outcome *CommandOutcome) string {
	if err := ctx.Err(); err != nil {
		return "Error: " + err.Error()
	}
	if mode != "ask" && mode != "workspace" && mode != "auto" && mode != "plan" {
		return "Error: invalid permission mode"
	}
	if mode == "plan" && !planAllows(call.Function.Name) {
		return "Error: tool unavailable in read-only plan mode"
	}
	var args arguments
	decoder := json.NewDecoder(strings.NewReader(call.Function.Arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil {
		return "Error: invalid arguments: " + err.Error()
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return "Error: invalid arguments: expected one JSON object"
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "Error: " + err.Error()
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "Error: workspace: " + err.Error()
	}
	name := call.Function.Name
	if name == "run_command" {
		if strings.TrimSpace(args.Command) == "" {
			return "Error: command is required"
		}
		if mode != "auto" && (confirm == nil || !confirm(ApprovalRequest{
			Prompt: "Run command in " + root + ":\n" + args.Command,
			Scope:  ApprovalScope{Operation: name, Root: root, Target: args.Command},
		})) {
			return "Error: command denied"
		}
		if outcome == nil {
			outcome = new(CommandOutcome)
		}
		result := commandObserved(ctx, root, args.Command, output, outcome)
		if outcome.State == CommandFailed {
			return withGoDiagnostics(args.Command, result)
		}
		return result
	}
	if name == "preview_multi_file_edit" || name == "multi_file_edit" {
		return w.multiEdit(ctx, root, args.Files, name == "multi_file_edit" && args.Apply, mode, confirm)
	}
	if name != "list_files" && name != "read_file" && name != "search" && name != "find_go_symbol" && name != "go_semantic" && name != "edit_file" && name != "edit_file_batch" {
		return "Error: unknown tool: " + name
	}
	if (name == "read_file" || name == "edit_file" || name == "edit_file_batch") && args.Path == "" {
		return "Error: path is required"
	}
	path, err := workspacePath(root, args.Path)
	if err != nil {
		return "Error: " + err.Error()
	}
	fsroot, err := os.OpenRoot(root)
	if err != nil {
		return "Error: workspace: " + err.Error()
	}
	defer fsroot.Close()
	switch name {
	case "list_files":
		return list(fsroot, root, path)
	case "read_file":
		return w.read(fsroot, root, path, args.StartLine, args.EndLine)
	case "go_semantic":
		return semanticGo(ctx, fsroot, root, path, args, mode, confirm)
	case "find_go_symbol":
		return goSymbols(ctx, fsroot, root, path, args.Symbol, w != nil && w.child)
	case "search":
		if args.Query == "" {
			return "Error: query is required"
		}
		query := []byte(args.Query)
		match := func(line []byte) bool { return bytes.Contains(line, query) }
		if args.Regexp {
			pattern, err := regexp.Compile(args.Query)
			if err != nil {
				return "Error: invalid regular expression: " + err.Error()
			}
			match = pattern.Match
		}
		return search(ctx, fsroot, root, path, match, w != nil && w.child)
	case "edit_file_batch":
		if !w.writeAllowed(path) {
			return "Error: path is not an existing authorized file"
		}
		if w.pathProtected(path) {
			return "Error: existing workspace change is protected; work in a clean copy"
		}
		return w.editMany(ctx, fsroot, root, path, args.Path, mode, args.Edits, true, confirm)
	case "edit_file":
		if !w.writeAllowed(path) {
			return "Error: path is not an existing authorized file"
		}
		if w.pathProtected(path) {
			return "Error: existing workspace change is protected; work in a clean copy"
		}
		if args.Old == nil || args.New == nil {
			return "Error: old and new are required"
		}
		return w.edit(ctx, fsroot, root, path, args.Path, *args.Old, *args.New, mode, confirm)
	}
	return "Error: unknown tool"
}

// workspacePath resolves every existing path component before checking containment.
func workspacePath(root, path string) (string, error) {
	if filepath.IsAbs(path) || filepath.VolumeName(path) != "" {
		return "", errors.New("path must be relative to the workspace")
	}
	joined := filepath.Join(root, path)
	resolved, err := filepath.EvalSymlinks(joined)
	if errors.Is(err, os.ErrNotExist) {
		// Only the final component may be missing; reject dangling symlinks.
		if _, statErr := os.Lstat(joined); statErr == nil {
			return "", errors.New("path is a dangling symlink")
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return "", statErr
		}
		parent, parentErr := filepath.EvalSymlinks(filepath.Dir(joined))
		if parentErr != nil {
			return "", parentErr
		}
		resolved = filepath.Join(parent, filepath.Base(joined))
	} else if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("path is outside the workspace")
	}
	return resolved, nil
}

func bounded(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	end := maxOutput
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "\n[output truncated]"
}

func (w *Workspace) read(fsroot *os.Root, root, path string, start, end *int) string {
	if start != nil && *start < 1 || end != nil && *end < 1 {
		return "Error: start_line and end_line must be positive"
	}
	if start != nil && end != nil && *start > *end {
		return "Error: start_line must be at or before end_line"
	}
	if w != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
	}
	data, info, err := readFile(fsroot, root, path)
	if err != nil {
		if w != nil && errors.Is(err, os.ErrNotExist) {
			delete(w.snapshots, path)
		}
		return "Error: " + err.Error()
	}
	if !utf8.Valid(data) {
		return "Error: file is not UTF-8"
	}
	selected := data
	if start != nil || end != nil {
		if start != nil {
			selected = skipLines(data, *start-1)
			if *start > 1 && len(selected) == 0 {
				return "Error: start_line is past the end of the file"
			}
		}
		if end != nil {
			count := *end
			if start != nil {
				count -= *start - 1
			}
			selected = selected[:len(selected)-len(skipLines(selected, count))]
		}
	}
	if w != nil {
		if w.snapshots == nil {
			w.snapshots = make(map[string]fileSnapshot)
		}
		w.snapshots[path] = snapshot(data, info)
	}
	return bounded(string(selected))
}

func skipLines(data []byte, count int) []byte {
	for count > 0 && len(data) > 0 {
		end := bytes.IndexAny(data, "\r\n")
		if end < 0 {
			return nil
		}
		next := end + 1
		if data[end] == '\r' && next < len(data) && data[next] == '\n' {
			next++
		}
		data = data[next:]
		count--
	}
	return data
}

type fileSnapshot struct {
	info os.FileInfo
	sum  [sha256.Size]byte
}

func snapshot(data []byte, info os.FileInfo) fileSnapshot {
	return fileSnapshot{info: info, sum: sha256.Sum256(data)}
}

func (s fileSnapshot) matches(other fileSnapshot) bool {
	return s.sum == other.sum && s.info.Mode() == other.info.Mode() && os.SameFile(s.info, other.info)
}

func readFile(fsroot *os.Root, root, path string) ([]byte, os.FileInfo, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return nil, nil, err
	}
	f, err := fsroot.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("not a regular file")
	}
	if info.Size() > maxFile {
		return nil, nil, errors.New("file exceeds 4 MiB limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > maxFile {
		return nil, nil, errors.New("file exceeds 4 MiB limit")
	}
	return data, info, nil
}

func list(fsroot *os.Root, root, path string) string {
	var out strings.Builder
	start, err := filepath.Rel(root, path)
	if err != nil {
		return "Error: " + err.Error()
	}
	err = fs.WalkDir(fsroot.FS(), filepath.ToSlash(start), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if out.Len() >= maxOutput {
			return fs.SkipAll
		}
		rel := p
		if rel == "." {
			return nil
		}
		out.WriteString(filepath.ToSlash(rel))
		if d.IsDir() {
			out.WriteString("/")
		} else if d.Type()&os.ModeSymlink != 0 {
			out.WriteString(" -> [symlink]")
		}
		out.WriteByte('\n')
		return nil
	})
	if err != nil {
		return "Error: " + err.Error()
	}
	return bounded(out.String())
}

func search(ctx context.Context, fsroot *os.Root, root, path string, match func([]byte) bool, omitHidden bool) string {
	var out strings.Builder
	start, err := filepath.Rel(root, path)
	if err != nil {
		return "Error: " + err.Error()
	}
	start = filepath.ToSlash(start)
	var ignores []ignoreRule
	for dir := "."; dir != start; {
		ignores = loadIgnoreRules(fsroot, dir, ignores)
		remaining := start
		if dir != "." {
			remaining = start[len(dir)+1:]
		}
		part, rest, _ := strings.Cut(remaining, "/")
		dir = filepath.ToSlash(filepath.Join(dir, part))
		if part == ".git" || (rest != "" && ignored(ignores, dir, true)) {
			return ""
		}
		if rest == "" {
			break
		}
	}
	err = fs.WalkDir(fsroot.FS(), start, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		for len(ignores) > 0 && !strings.HasPrefix(p, ignores[len(ignores)-1].base) {
			ignores = ignores[:len(ignores)-1]
		}
		if d.Name() == ".git" || (omitHidden && d.Name() != "." && strings.HasPrefix(d.Name(), ".")) || ignored(ignores, p, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			ignores = loadIgnoreRules(fsroot, p, ignores)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, _, err := readFile(fsroot, root, filepath.Join(root, filepath.FromSlash(p)))
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 4096), maxFile+1)
		for line := 1; scanner.Scan(); line++ {
			if match(scanner.Bytes()) {
				fmt.Fprintf(&out, "%s:%d:%s\n", p, line, scanner.Bytes())
				if out.Len() >= maxOutput {
					return fs.SkipAll
				}
			}
		}
		return scanner.Err()
	})
	if err != nil {
		return "Error: " + err.Error()
	}
	return bounded(out.String())
}

func (w *Workspace) edit(ctx context.Context, fsroot *os.Root, root, path, requested, old, replacement, mode string, confirm func(ApprovalRequest) bool) string {
	return w.editMany(ctx, fsroot, root, path, requested, mode, []textEdit{{Old: &old, New: &replacement}}, false, confirm)
}

func (w *Workspace) editMany(ctx context.Context, fsroot *os.Root, root, path, requested, mode string, edits []textEdit, batch bool, confirm func(ApprovalRequest) bool) string {
	original, info, err := readFile(fsroot, root, path)
	creating := errors.Is(err, os.ErrNotExist)
	if err != nil && !creating {
		return "Error: " + err.Error()
	}
	var before fileSnapshot
	if !creating {
		before = snapshot(original, info)
	}
	if w != nil {
		w.mu.Lock()
		saved, read := w.snapshots[path]
		w.mu.Unlock()
		if read && (creating || !saved.matches(before)) {
			return "Error: edit conflict: file changed since read_file; read the file again"
		}
		if !read && !creating {
			return "Error: read the file with read_file before editing it"
		}
	}
	if !utf8.Valid(original) {
		return "Error: file is not UTF-8"
	}
	if creating && batch {
		return "Error: batch edits require an existing file"
	}
	updated, diff, err := prepareEdits(original, edits, creating, batch)
	if err != nil {
		return "Error: " + err.Error()
	}
	if len(updated) > maxFile {
		return "Error: edited file exceeds 4 MiB limit"
	}
	oldNewlines, newNewlines := newlineKinds(original), newlineKinds(updated)
	if newNewlines != 0 && (newNewlines&(newNewlines-1) != 0 || (oldNewlines != 0 && oldNewlines != newNewlines)) {
		return "Error: edit would change or mix newline styles"
	}
	rel, _ := filepath.Rel(root, path)
	label := filepath.ToSlash(rel)
	oldLabel := label
	if creating {
		oldLabel = "/dev/null"
	}
	preview := "--- " + oldLabel + "\n+++ " + label + "\n" + diff
	operation := "edit_file"
	if creating {
		operation = "create_file"
	} else if batch {
		operation = "edit_file_batch"
	}
	if mode == "ask" && (confirm == nil || !confirm(ApprovalRequest{
		Prompt: "Apply edit?\n" + preview,
		Scope:  ApprovalScope{Operation: operation, Root: root, Target: label},
	})) {
		return "Error: edit denied"
	}
	if w != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return "Error: " + err.Error()
	}
	again, err := workspacePath(root, requested)
	if err != nil || again != path {
		return "Error: edit conflict: path changed"
	}
	if creating {
		err = createFile(fsroot, rel, updated)
	} else {
		var after fileSnapshot
		after, err = replaceFile(ctx, fsroot, root, path, rel, before, updated)
		if err == nil && w != nil {
			w.snapshots[path] = after
		}
	}
	if err != nil {
		return "Error: " + err.Error()
	}
	if !creating {
		w.observeChange(label, original, updated)
	}
	return "Edit applied.\n" + bounded(preview)
}

func createFile(root *os.Root, rel string, data []byte) error {
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if errors.Is(err, os.ErrExist) {
		return errors.New("edit conflict: file already exists")
	}
	if err != nil {
		return err
	}
	info, statErr := f.Stat()
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		if current, lookupErr := root.Lstat(rel); statErr == nil && lookupErr == nil && os.SameFile(info, current) {
			err = errors.Join(err, root.Remove(rel))
		}
		return err
	}
	return nil
}

func replaceFile(ctx context.Context, fsroot *os.Root, root, path, rel string, before fileSnapshot, data []byte) (fileSnapshot, error) {
	dir, err := fsroot.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return fileSnapshot{}, err
	}
	defer dir.Close()
	temp := ".kero-edit-" + rand.Text()
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fileSnapshot{}, err
	}
	removeTemp := true
	defer func() {
		if removeTemp {
			_ = dir.Remove(temp)
		}
	}()
	_, writeErr := f.Write(data)
	chmodErr := f.Chmod(before.info.Mode().Perm())
	info, statErr := f.Stat()
	if err := errors.Join(writeErr, chmodErr, statErr, f.Close()); err != nil {
		return fileSnapshot{}, err
	}
	current, currentInfo, err := readFile(fsroot, root, path)
	if err != nil || !before.matches(snapshot(current, currentInfo)) {
		return fileSnapshot{}, errors.New("edit conflict: file changed; read the file again")
	}
	if err := ctx.Err(); err != nil {
		return fileSnapshot{}, err
	}
	// Go 1.24 lacks os.Root.Rename. Verify the parent and both entries
	// before publishing the staged file with a same-directory rename.
	if resolved, err := workspacePath(root, rel); err != nil || resolved != path {
		return fileSnapshot{}, errors.New("edit conflict: path changed")
	}
	stagedDir, dirErr := dir.Stat(".")
	currentDir, currentDirErr := os.Stat(filepath.Dir(path))
	stagedPath := filepath.Join(filepath.Dir(path), temp)
	currentTemp, tempErr := os.Lstat(stagedPath)
	destination, destErr := os.Lstat(path)
	if dirErr != nil || currentDirErr != nil || tempErr != nil || destErr != nil ||
		!os.SameFile(stagedDir, currentDir) || !os.SameFile(info, currentTemp) ||
		!destination.Mode().IsRegular() || !os.SameFile(before.info, destination) {
		return fileSnapshot{}, errors.New("edit conflict: path changed")
	}
	if destination.Size() != currentInfo.Size() || !destination.ModTime().Equal(currentInfo.ModTime()) {
		return fileSnapshot{}, errors.New("edit conflict: file changed; read the file again")
	}
	if err := os.Rename(stagedPath, path); err != nil {
		return fileSnapshot{}, err
	}
	removeTemp = false
	return snapshot(data, info), nil
}

// newlineKinds identifies LF, CRLF, and standalone CR without normalizing them.
func newlineKinds(data []byte) uint8 {
	var kinds uint8
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '\r':
			if i+1 < len(data) && data[i+1] == '\n' {
				kinds |= 2
				i++
			} else {
				kinds |= 4
			}
		case '\n':
			kinds |= 1
		}
	}
	return kinds
}

func diffLines(old, replacement string) string {
	var out strings.Builder
	for _, line := range strings.Split(old, "\n") {
		out.WriteString("-" + line + "\n")
	}
	for _, line := range strings.Split(replacement, "\n") {
		out.WriteString("+" + line + "\n")
	}
	return out.String()
}

type cappedWriter struct {
	buf       bytes.Buffer
	truncated bool
	tail      []byte
	output    func(string)
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if w.output != nil {
		w.output(string(p))
	}
	const tailBytes = 8 << 10
	if n >= tailBytes {
		w.tail = append(w.tail[:0], p[n-tailBytes:]...)
	} else {
		excess := max(0, len(w.tail)+n-tailBytes)
		if excess > 0 {
			copy(w.tail, w.tail[excess:])
			w.tail = w.tail[:len(w.tail)-excess]
		}
		w.tail = append(w.tail, p...)
	}
	remaining := maxOutput - w.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = w.buf.Write(p[:remaining])
		} else {
			_, _ = w.buf.Write(p)
		}
	}
	if n > remaining {
		w.truncated = true
	}
	return n, nil
}

func command(ctx context.Context, root, command string, onOutput func(string)) string {
	return commandObserved(ctx, root, command, onOutput, nil)
}

func commandObserved(ctx context.Context, root, command string, onOutput func(string), outcome *CommandOutcome) string {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd.exe", "/C", command)
	} else {
		cmd = exec.Command("/bin/sh", "-c", command)
	}
	return processObserved(ctx, root, cmd, onOutput, outcome, 2*time.Minute)
}

func processObserved(ctx context.Context, root string, cmd *exec.Cmd, onOutput func(string), outcome *CommandOutcome, timeout time.Duration) string {
	record := func(state CommandState, ps *os.ProcessState) {
		if outcome == nil {
			return
		}
		*outcome = CommandOutcome{State: state}
		if ps != nil && ps.ExitCode() >= 0 {
			outcome.HasExitCode, outcome.ExitCode = true, ps.ExitCode()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "Error: " + err.Error()
	}
	cmd.Dir = root
	var output cappedWriter
	output.output = onOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = 2 * time.Second
	process, err := prepareProcess(cmd)
	if err != nil {
		return "Error: " + err.Error()
	}
	defer process.close()
	if err := ctx.Err(); err != nil {
		return "Error: " + err.Error()
	}
	if err = cmd.Start(); err != nil {
		return "Error: " + err.Error()
	}
	if err = process.started(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		record(CommandFailed, cmd.ProcessState)
		return "Error: " + err.Error()
	}
	done := make(chan struct{})
	type cleanupResult struct {
		cancelled bool
		err       error
	}
	killed := make(chan cleanupResult, 1)
	go func() {
		select {
		case <-ctx.Done():
			killed <- cleanupResult{cancelled: true, err: process.kill(cmd)}
		case <-done:
			killed <- cleanupResult{}
		}
	}()
	err = cmd.Wait()
	close(done)
	cleanup := <-killed
	result := output.buf.String()
	if output.truncated {
		result = result[:maxOutput-len(output.tail)] + "\n[output truncated; final output follows]\n" + string(output.tail)
	}
	if cleanup.cancelled {
		record(CommandCanceled, nil)
		if cleanup.err != nil {
			return result + "\nError: " + ctx.Err().Error() + "; process tree cleanup failed: " + cleanup.err.Error()
		}
		return result + "\nError: " + ctx.Err().Error()
	}
	if err != nil {
		record(CommandFailed, cmd.ProcessState)
		return result + "\nError: " + err.Error()
	}
	record(CommandPassed, cmd.ProcessState)
	return result + "\nExit code: 0"
}
