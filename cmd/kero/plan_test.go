package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"kero/internal/config"
)

func TestPlanCanResume(t *testing.T) {
	opts, err := parseStartupOptions([]string{"--plan", "--resume", "example"})
	if err != nil || !opts.plan || opts.resume != "example" {
		t.Fatalf("unexpected options: %+v, %v", opts, err)
	}
}

// Exercise the real config command, then plain launch and the startup override.
func TestPlanPermissionThroughCLI(t *testing.T) {
	configureHeadlessTest(t, "http://127.0.0.1:1/v1")
	t.Setenv("KERO_CLI_TEST_HELPER", "1")
	t.Setenv("TERM", "dumb")

	root := t.TempDir()
	call := func(input string, args ...string) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCLIHelper$", "--"}, args...)...)
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("kero %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	wantPermission := func(want string) {
		t.Helper()
		c, err := config.Load()
		if err != nil || c.Permission != want {
			t.Fatalf("saved permission = %q, %v; want %q", c.Permission, err, want)
		}
	}

	requireMode := func(out, mode string) {
		t.Helper()
		if !strings.Contains(out, "Permission  "+mode) {
			t.Fatalf("startup did not show %s: %s", mode, out)
		}
	}
	requireMode(call("/exit\n", "--plan"), "plan")
	wantPermission("auto")
	call("3\nplan\n4\n", "config")
	wantPermission("plan")
	requireMode(call("/exit\n"), "plan")
}
