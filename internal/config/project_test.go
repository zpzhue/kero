package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectConfigurationOnlyNarrowlyOverridesUserSettings(t *testing.T) {
	user := Config{Permission: "auto", DefaultProfile: "default", Profiles: map[string]Profile{
		"default": {BaseURL: "https://example.invalid/v1", Model: "main"},
		"review":  {BaseURL: "https://example.invalid/v1", Model: "review"},
	}, ProjectProfileAllowlist: []string{"review"}}
	root := t.TempDir()
	path := filepath.Join(root, ProjectFile)
	write := func(data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"profile":"review","plan_only":true}`)
	cfg, err := user.ForWorkspace(root)
	if err != nil || cfg.Permission != "plan" || !cfg.ProjectPlanOnly || user.Permission != "auto" {
		t.Fatalf("wrong overlay: %+v (%v)", cfg, err)
	}
	for explicit, want := range map[string]string{"": "review", "default": "default"} {
		d, err := cfg.RouteProfile("summarize", explicit)
		if err != nil || d.Name != want {
			t.Fatalf("precedence %q: %+v (%v)", explicit, d, err)
		}
	}
	for _, bad := range []string{`{"profile":"default"}`, `{"base_url":"https://unknown.invalid"}`, `{"permission":"auto"}`, `null`, `{} {}`} {
		write(bad)
		if _, err := user.ForWorkspace(root); err == nil {
			t.Fatalf("accepted disallowed workspace configuration: %s", bad)
		}
	}
}
