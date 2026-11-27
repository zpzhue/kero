package agent

import (
	"testing"

	"kero/internal/config"
	"kero/internal/contextbudget"
	"kero/internal/modelinfo"
	"kero/internal/provider"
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
