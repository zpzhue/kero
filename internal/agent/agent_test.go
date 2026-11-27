package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"kero/internal/config"
	"kero/internal/contextbudget"
	"kero/internal/modelinfo"
	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

func TestCommandOfExtractsRunCommand(t *testing.T) {
	cases := []struct {
		name string
		call provider.ToolCall
		want string
	}{
		{"plain", provider.ToolCall{Function: provider.FunctionCall{Name: "run_command", Arguments: `{"command":"go test ./..."}`}}, "go test ./..."},
		{"escaped", provider.ToolCall{Function: provider.FunctionCall{Name: "run_command", Arguments: `{"command":"echo \"hi\"\n"}`}}, "echo \"hi\"\n"},
		{"other tool", provider.ToolCall{Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"a"}`}}, ""},
		{"invalid json", provider.ToolCall{Function: provider.FunctionCall{Name: "run_command", Arguments: `nope`}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := commandOf(tc.call); got != tc.want {
				t.Fatalf("commandOf() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBudget(t *testing.T) {
	cases := []struct {
		name string
		limits modelinfo.Limits
		want contextbudget.Limits
	}{
		{"fallback", modelinfo.Limits{}, contextbudget.Limits{MaxWindow: modelinfo.DefaultWindow, ReserveOutput: modelinfo.DefaultWindow / 8}},
		{"output cap", modelinfo.Limits{Window: 8000, MaxOutput: 300}, contextbudget.Limits{MaxWindow: 8000, ReserveOutput: 300}},
		{"input cap", modelinfo.Limits{Window: 8000, MaxInput: 4000, MaxOutput: 300}, contextbudget.Limits{MaxWindow: 8000, ReserveOutput: 4000}},
		{"small window", modelinfo.Limits{Window: 1}, contextbudget.Limits{MaxWindow: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Budget(tc.limits); got != tc.want {
				t.Fatalf("Budget() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestTargetUsesConfiguredCredential(t *testing.T) {
	t.Setenv("KERO_TEST_DISCOVERY_KEY", "secret")
	profile := config.Profile{BaseURL: "https://example.com/v1", Model: "model", APIKeyEnv: "KERO_TEST_DISCOVERY_KEY"}
	target, ok := Target(profile)
	if !ok || target.BaseURL != profile.BaseURL || target.Model != profile.Model || target.KeyEnv != profile.APIKeyEnv || target.APIKey != "secret" {
		t.Fatal("Target did not preserve the discovery route and credential")
	}
	profile.APIKeyEnv = "KERO_TEST_DISCOVERY_MISSING_KEY"
	t.Setenv(profile.APIKeyEnv, "")
	if _, ok := Target(profile); ok {
		t.Fatal("Target accepted a missing configured credential")
	}
}

func TestRequestLimitKeepsToolResultsAndAllowsNextTurn(t *testing.T) {
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", t.TempDir())
	case "darwin":
		t.Setenv("HOME", t.TempDir())
	default:
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		if requests <= 32 {
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call%d\",\"type\":\"function\",\"function\":{\"name\":\"list_files\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", requests)
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"continued\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer server.Close()
	root := t.TempDir()
	s, messages, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runner := Runner{Session: s, Workspace: new(tools.Workspace), Root: root, Permission: "auto", Client: provider.Client{BaseURL: server.URL, Model: "test"}, Window: 32768, Messages: messages}
	err = runner.Send(context.Background(), "work", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "32 requests") || requests != 32 {
		t.Fatalf("limit: requests=%d error=%v", requests, err)
	}
	if last := runner.Messages[len(runner.Messages)-1]; last.Role != "tool" || last.ToolCallID != "call32" {
		t.Fatalf("last result missing: %#v", last)
	}
	if err := runner.Send(context.Background(), "continue", nil, nil); err != nil {
		t.Fatalf("continuation: %v", err)
	}
	if last := runner.Messages[len(runner.Messages)-1]; last.Content != "continued" {
		t.Fatalf("continuation response: %#v", last)
	}
}
