package tools

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func semanticGo(ctx context.Context, fsroot *os.Root, root, path string, args arguments, mode string, confirm func(ApprovalRequest) bool) string {
	op := args.Operation
	if op != "definition" && op != "references" && op != "check" {
		return "Error: operation must be definition, references, or check"
	}
	if filepath.Ext(path) != ".go" || args.Path == "" {
		return "Error: choose an existing workspace .go file"
	}
	file, _, err := readFile(fsroot, root, path)
	if err != nil {
		return "Error: cannot read Go source in this workspace"
	}
	arg := path
	offset := 0
	if op != "check" {
		lines := bytes.Split(file, []byte{'\n'})
		if args.Line < 1 || args.Line > len(lines) || args.Column < 1 || args.Column > len(lines[args.Line-1]) {
			return "Error: line and UTF-8 byte column must identify a position in the file"
		}
		for _, line := range lines[:args.Line-1] {
			offset += len(line) + 1
		}
		offset += args.Column - 1
		arg = fmt.Sprintf("%s:#%d", path, offset)
	}
	binary, err := exec.LookPath("gopls")
	if err != nil {
		if op == "check" {
			return "Error: gopls is not installed or not on PATH; diagnostics did not run"
		}
		name := goIdentifierAt(file, offset)
		if name == "" {
			return "Error: gopls is not on PATH and no Go identifier was found at the requested position"
		}
		return "gopls unavailable; same-spelling candidates only, not semantic references.\n" + goSymbols(ctx, fsroot, root, root, name, false)
	}
	if mode != "auto" && (confirm == nil || !confirm(ApprovalRequest{
		Prompt: fmt.Sprintf("Run gopls %s for %s?\nThis queries Go tooling in the current checkout without network downloads.", op, args.Path),
		Scope:  ApprovalScope{Operation: "go_semantic", Root: root, Target: op + " " + arg},
	})) {
		return "Error: gopls request denied"
	}
	cmd := exec.Command(binary, op, arg)
	cmd.Env = semanticEnv()
	var outcome CommandOutcome
	result := processObserved(ctx, root, cmd, nil, &outcome, 18*time.Second)
	result = strings.ReplaceAll(result, root+string(filepath.Separator), "")
	if outcome.State != CommandPassed {
		return bounded("Error: gopls " + op + " did not complete successfully.\n" + result)
	}
	if op == "check" {
		if strings.TrimSpace(result) == "Exit code: 0" {
			return "gopls diagnostics: no diagnostics reported for the selected file."
		}
		return bounded("gopls file diagnostics (not a test run):\n" + result)
	}
	return bounded("gopls semantic " + op + " (current Go build configuration):\n" + result)
}

func semanticEnv() []string {
	// Do not pass model keys, package-driver overrides or project environment hooks.
	keys := []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "TEMP", "TMP", "TMPDIR", "LOCALAPPDATA", "XDG_CACHE_HOME", "GOPATH", "GOROOT", "GOCACHE", "GOMODCACHE", "GOOS", "GOARCH", "CGO_ENABLED"}
	env := []string{"GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOENV=off", "GOPACKAGESDRIVER=off", "GOTELEMETRY=off", "GOFLAGS=-mod=readonly"}
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func goIdentifierAt(src []byte, offset int) string {
	set := token.NewFileSet()
	f, _ := parser.ParseFile(set, "input.go", src, 0)
	if f == nil {
		return ""
	}
	var found string
	ast.Inspect(f, func(node ast.Node) bool {
		if x, ok := node.(*ast.Ident); ok && set.Position(x.Pos()).Offset <= offset && offset < set.Position(x.End()).Offset {
			found = x.Name
		}
		return found == ""
	})
	return found
}
