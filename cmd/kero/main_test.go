package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"kero/internal/config"
	"kero/internal/provider"
	"kero/internal/session"
)

func TestStartupOptions(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want startupOptions
		bad  bool
	}{
		{[]string{"--resume", "abc"}, startupOptions{resume: "abc"}, false},
		{[]string{"-resume", "abc"}, startupOptions{resume: "abc"}, false},
		{[]string{"-resume=abc"}, startupOptions{resume: "abc"}, false},
		{[]string{"--s", "abc"}, startupOptions{resume: "abc"}, false},
		{[]string{"--resume", "-c"}, startupOptions{resume: "-c"}, false},
		{[]string{"-s", "abc"}, startupOptions{resume: "abc"}, false},
		{[]string{"-r"}, startupOptions{selectSession: true}, false},
		{[]string{"--select"}, startupOptions{selectSession: true}, false},
		{[]string{"-select"}, startupOptions{selectSession: true}, false},
		{[]string{"--r"}, startupOptions{selectSession: true}, false},
		{[]string{"-c"}, startupOptions{continueLast: true}, false},
		{[]string{"--continue"}, startupOptions{continueLast: true}, false},
		{[]string{"-continue"}, startupOptions{continueLast: true}, false},
		{[]string{"--c"}, startupOptions{continueLast: true}, false},
		{[]string{"-v"}, startupOptions{version: true}, false},
		{[]string{"-version"}, startupOptions{version: true}, false},
		{[]string{"--v"}, startupOptions{version: true}, false},
		{[]string{"-r", "-c"}, startupOptions{}, true},
		{[]string{"-c", "--resume", "abc"}, startupOptions{}, true},
		{[]string{"-s", "abc", "--resume", "abc"}, startupOptions{}, true},
		{[]string{"-r", "abc"}, startupOptions{}, true},
		{[]string{"--resume="}, startupOptions{}, true},
		{[]string{"-v", "-c"}, startupOptions{}, true},
		{[]string{"-sabc", "--resume", "other"}, startupOptions{}, true},
		{[]string{"--resume", "abc", "--", "-r"}, startupOptions{}, true},
	} {
		got, err := parseStartupOptions(tc.args)
		if tc.bad {
			if err == nil {
				t.Errorf("%v: expected error", tc.args)
			}
		} else if err != nil || got != tc.want {
			t.Errorf("%v: got %+v, %v; want %+v", tc.args, got, err, tc.want)
		}
	}
	if _, err := parseStartupOptions([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help: %v", err)
	}
}

func TestCLIHelper(t *testing.T) {
	if os.Getenv("KERO_CLI_TEST_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"kero"}, os.Args[i+1:]...)
			if err := run(); err != nil {
				_, _ = os.Stderr.WriteString(err.Error())
				os.Exit(2)
			}
			os.Exit(0)
		}
	}
	os.Exit(3)
}

func TestStartupCLIWorkspaceAndLatest(t *testing.T) {
	configDir := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", configDir)
	case "darwin":
		t.Setenv("HOME", configDir)
	default:
		t.Setenv("XDG_CONFIG_HOME", configDir)
	}
	t.Setenv("KERO_CLI_TEST_HELPER", "1")
	t.Setenv("TERM", "dumb")
	if err := config.Save(config.Config{BaseURL: "http://127.0.0.1:1/v1", Model: "test-model", Permission: "ask"}); err != nil {
		t.Fatal(err)
	}
	root, other, empty := t.TempDir(), t.TempDir(), t.TempDir()
	makeSession := func(dir, message string) string {
		s, _, err := session.Open("", dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AppendMessage(provider.Message{Role: "user", Content: message}); err != nil {
			t.Fatal(err)
		}
		id := s.ID()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := makeSession(root, "old task")
	latest := makeSession(root, "latest task 你好")
	foreign := makeSession(other, "foreign task")
	configBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	olderTime := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(configBase, "kero", "sessions", old+".jsonl"), olderTime, olderTime); err != nil {
		t.Fatal(err)
	}
	call := func(dir string, args ...string) (string, error) {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCLIHelper$", "--"}, args...)...)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader("/exit\n")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := call(root, "-c")
	if err != nil || !strings.Contains(out, latest) || !strings.Contains(out, "latest task 你好") || strings.Contains(out, "foreign task") {
		t.Fatalf("continue: %s, %v", out, err)
	}
	out, err = call(root, "-s", old)
	if err != nil || !strings.Contains(out, old) || !strings.Contains(out, "old task") {
		t.Fatalf("short ID: %s, %v", out, err)
	}
	out, err = call(root, "--resume", old)
	if err != nil || !strings.Contains(out, old) {
		t.Fatalf("long ID: %s, %v", out, err)
	}
	out, err = call(root, "--resume", foreign)
	if err == nil || !strings.Contains(out, "different root") {
		t.Fatalf("foreign: %s, %v", out, err)
	}
	out, err = call(empty, "-c")
	if err == nil || !strings.Contains(out, "no resumable sessions") {
		t.Fatalf("empty: %s, %v", out, err)
	}
	out, err = call(root, "-r")
	if err == nil || !strings.Contains(out, "requires an interactive terminal") {
		t.Fatalf("noninteractive: %s, %v", out, err)
	}
	out, err = call(root, "-r", "-c")
	if err == nil || !strings.Contains(out, "-c, --continue") {
		t.Fatalf("conflicting: %s, %v", out, err)
	}
	out, err = call(root, "--help")
	if err != nil {
		t.Fatalf("help: %s, %v", out, err)
	}
	for _, line := range []string{"-c, --continue", "-r, --select", "-s, --resume <session-id>", "-v, --version", "-h, --help", "kero config [path]"} {
		if strings.Count(out, line) != 1 {
			t.Errorf("help must contain %q once: %s", line, out)
		}
	}
	if strings.Count(out, "<session-id>") != 1 {
		t.Errorf("session ID placeholder should appear once: %s", out)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCLIHelper$", "--", "config")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader("0\n")
	configOut, configErr := cmd.CombinedOutput()
	if configErr != nil || !strings.Contains(string(configOut), "Profiles:") || !strings.Contains(string(configOut), "Cancel") || !strings.Contains(string(configOut), "Configuration cancelled") {
		t.Fatalf("configuration menu: %s, %v", configOut, configErr)
	}
	out, err = call(root, "-v")
	if err != nil || !strings.Contains(out, "kero dev") {
		t.Fatalf("version: %s, %v", out, err)
	}
	items, err := session.List(empty)
	if err != nil || len(items) != 0 {
		t.Fatalf("empty workspace changed: %+v, %v", items, err)
	}
	chosen, err := startupResume(root, startupOptions{selectSession: true}, true, func(items []session.Summary) (string, error) {
		if len(items) != 2 || items[0].ID != latest {
			t.Fatalf("selection items: %+v", items)
		}
		return old, nil
	})
	if err != nil || chosen != old {
		t.Fatalf("selection: %q, %v", chosen, err)
	}
	path := filepath.Join(configBase, "kero", "sessions", latest+".jsonl")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := startupResume(root, startupOptions{selectSession: true}, true, func([]session.Summary) (string, error) { return "", nil })
	after, readErr := os.ReadFile(path)
	if err != nil || readErr != nil || cancelled != "" || !bytes.Equal(before, after) {
		t.Fatal("cancelled selection changed session history")
	}
}

func TestCLIEndsPartialReplyBeforeInterruptionLabel(t *testing.T) {
	configDir := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", configDir)
	case "darwin":
		t.Setenv("HOME", configDir)
	default:
		t.Setenv("XDG_CONFIG_HOME", configDir)
	}
	t.Setenv("KERO_CLI_TEST_HELPER", "1")
	t.Setenv("TERM", "dumb")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n"+
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	err := config.Save(config.Config{
		DefaultProfile: "fake",
		Profiles:       map[string]config.Profile{"fake": {BaseURL: server.URL + "/v1", Model: "test-model", ContextTokens: 8000}},
		Permission:     "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCLIHelper$", "--")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader("hello\n/exit\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "partial\n(Reply interrupted)") {
		t.Fatalf("interruption label did not start after the partial reply:\n%s", out)
	}
}
