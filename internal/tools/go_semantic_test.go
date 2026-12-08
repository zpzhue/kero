package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kero/internal/provider"
)

func callGo(operation, path string, line, column int) provider.ToolCall {
	args := fmt.Sprintf(`{"path":%q,"operation":%q,"line":%d,"column":%d}`, path, operation, line, column)
	return provider.ToolCall{Function: provider.FunctionCall{Name: "go_semantic", Arguments: args}}
}

func goSemanticFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":       "module example.invalid/fixture\n\ngo 1.24\n",
		"main.go":      "package fixture\n\nfunc Target() int { return 3 }\n",
		"caller.go":    "package fixture\n\nfunc caller() int { return Target() }\n",
		"unrelated.go": "package fixture\n\ntype Other struct{}\nfunc (Other) Target() string {return \"different\"}\nfunc other() string {return (Other{}).Target()}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestGoSemanticMissingBinaryIsClearlyCandidateOnly(t *testing.T) {
	root := goSemanticFixture(t)
	t.Setenv("PATH", t.TempDir())
	result := Execute(context.Background(), root, "auto", callGo("references", "main.go", 3, 6), nil)
	if !strings.Contains(result, "candidates only") || !strings.Contains(result, "Target") {
		t.Fatalf("ambiguous fallback: %s", result)
	}
	result = Execute(context.Background(), root, "auto", callGo("check", "main.go", 0, 0), nil)
	if !strings.Contains(result, "diagnostics did not run") {
		t.Fatalf("diagnostics succeeded unexpectedly: %s", result)
	}
	if reply := Execute(context.Background(), root, "plan", callGo("references", "main.go", 3, 6), nil); !strings.Contains(reply, "read-only plan") {
		t.Fatalf("Plan allowed an external process tool: %s", reply)
	}
}

func TestGoSemanticRealGopls(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("install gopls to exercise real semantic queries")
	}
	root := goSemanticFixture(t)
	approved := false
	w := new(Workspace)
	reply, _ := w.ExecuteWithApproval(context.Background(), root, "ask", callGo("references", "main.go", 3, 6), func(req ApprovalRequest) bool {
		approved = req.Scope.Operation == "go_semantic"
		return approved
	}, nil)
	if !approved || !strings.Contains(reply, "gopls semantic references") || !strings.Contains(reply, "caller.go:3:") || strings.Contains(reply, "unrelated.go") {
		t.Fatalf("references did not distinguish same-name symbols: %s", reply)
	}
	definition := Execute(context.Background(), root, "auto", callGo("definition", "caller.go", 3, 29), nil)
	if !strings.Contains(definition, "gopls semantic definition") || !strings.Contains(definition, "main.go:3:") {
		t.Fatalf("definition did not resolve to the actual symbol: %s", definition)
	}
	if denied := Execute(context.Background(), root, "ask", callGo("references", "main.go", 3, 6), nil); !strings.Contains(denied, "denied") {
		t.Fatalf("approval not enforced: %s", denied)
	}
	name := filepath.Join(root, "diagnostic.go")
	if err := os.WriteFile(name, []byte("package fixture\nvar number int = \"wrong\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reply = Execute(context.Background(), root, "auto", callGo("check", "diagnostic.go", 0, 0), nil)
	if !strings.Contains(reply, "diagnostic.go:2:") || !strings.Contains(reply, "cannot use") {
		t.Fatalf("gopls did not report the actual compiler diagnostic: %s", reply)
	}
}
