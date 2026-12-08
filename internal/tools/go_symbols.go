package tools

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// goSymbols works without starting a process or downloading modules. Its
// reference results are spelling matches, never asserted to be semantic uses.
func goSymbols(ctx context.Context, fsroot *os.Root, root, path, name string, omitHidden bool) string {
	if name == "_" || !token.IsIdentifier(name) {
		return "Error: symbol must be a Go identifier"
	}
	start, err := filepath.Rel(root, path)
	if err != nil {
		return "Error: invalid search root"
	}
	start = filepath.ToSlash(start)
	for _, part := range strings.Split(start, "/") {
		if part == ".git" {
			return "Error: cannot inspect .git as source"
		}
	}
	fset := token.NewFileSet()
	var defs, refs, tests []string
	var ignores []ignoreRule
	if start != "." {
		dir := "."
		parts := strings.Split(start, "/")
		for i, part := range parts {
			ignores = loadIgnoreRules(fsroot, dir, ignores)
			dir = filepath.ToSlash(filepath.Join(dir, part))
			if i < len(parts)-1 && ignored(ignores, dir, true) {
				return "Search path is ignored."
			}
		}
	}
	visited, parsed, skipped := 0, 0, 0
	limited := false
	err = fs.WalkDir(fsroot.FS(), start, func(p string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			skipped++
			return nil
		}
		visited++
		if visited > 20000 || parsed >= 1500 || len(defs)+len(refs)+len(tests) >= 512 {
			limited = true
			return fs.SkipAll
		}
		for len(ignores) > 0 && !strings.HasPrefix(p, ignores[len(ignores)-1].base) {
			ignores = ignores[:len(ignores)-1]
		}
		if entry.Name() == ".git" || (omitHidden && entry.Name() != "." && strings.HasPrefix(entry.Name(), ".")) || ignored(ignores, p, entry.IsDir()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			ignores = loadIgnoreRules(fsroot, p, ignores)
			return nil
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		data, _, err := readFile(fsroot, root, filepath.Join(root, filepath.FromSlash(p)))
		if err != nil || len(data) > 1<<20 {
			skipped++
			return nil
		}
		parsed++
		// Keep positions but avoid parser-local object resolution, which is
		// insufficient to resolve imported names or method receivers.
		file, err := parser.ParseFile(fset, p, data, parser.SkipObjectResolution)
		if err != nil {
			skipped++
		}
		if file == nil {
			return nil
		}
		decls := make(map[*ast.Ident]string)
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncDecl:
				decls[n.Name] = "func"
				if n.Recv != nil {
					decls[n.Name] = "method"
				}
			case *ast.TypeSpec:
				decls[n.Name] = "type"
			case *ast.ValueSpec:
				for _, ident := range n.Names {
					decls[ident] = "value"
				}
			}
			return true
		})
		ast.Inspect(file, func(n ast.Node) bool {
			ident, ok := n.(*ast.Ident)
			if !ok || ident.Name != name {
				return true
			}
			if len(defs)+len(refs)+len(tests) >= 512 {
				limited = true
				return false
			}
			pos := fset.PositionFor(ident.Pos(), false)
			loc := fmt.Sprintf("%q:%d:%d", p, pos.Line, pos.Column)
			if kind, ok := decls[ident]; ok {
				defs = append(defs, loc+" ("+kind+")")
			} else if strings.HasSuffix(p, "_test.go") {
				tests = append(tests, loc)
			} else {
				refs = append(refs, loc)
			}
			return true
		})
		return nil
	})
	if err != nil {
		return "Error: " + err.Error()
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Go symbol %q: %d files parsed; %d unreadable or with syntax errors. Candidates match by name, not type identity; build tags are not evaluated.\n", name, parsed, skipped)
	if limited {
		out.WriteString("Search budget reached; narrow the path. Results are incomplete.\n")
	}
	for _, group := range []struct {
		label string
		items []string
	}{{"Definitions", defs}, {"Reference candidates", refs}, {"Related test candidates", tests}} {
		fmt.Fprintf(&out, "%s (%d):\n", group.label, len(group.items))
		for _, item := range group.items {
			out.WriteString(item + "\n")
		}
	}
	return bounded(out.String())
}
