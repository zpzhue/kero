package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"kero/internal/provider"
)

func useTempConfig(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", t.TempDir())
	case "darwin":
		t.Setenv("HOME", t.TempDir())
	default:
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
}

func sessionPath(t *testing.T, id string) string {
	t.Helper()
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "kero", "sessions", id+".jsonl")
}

func TestUnusedSessionLeavesNoFile(t *testing.T) {
	useTempConfig(t)
	root := t.TempDir()
	s, _, err := Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if s.Started() {
		t.Fatal("unused session reported as started")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sessionPath(t, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused session file exists: %v", err)
	}
	list, err := List(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("unused session appears in list: %#v", list)
	}
}

func TestEventsWithoutMessagesAreNotSaved(t *testing.T) {
	useTempConfig(t)
	root := t.TempDir()
	s, _, err := Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.AppendEvent("note", map[string]string{"text": "buffered"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sessionPath(t, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("event-only session file exists: %v", err)
	}
}

func TestFirstMessageCreatesHeaderAndFlushesEvents(t *testing.T) {
	useTempConfig(t)
	root := t.TempDir()
	s, _, err := Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if s.Started() {
		t.Fatal("session started before its first message")
	}
	if err := s.AppendEvent("note", map[string]string{"text": "first"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent("note", map[string]string{"text": "second"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendMessage(provider.Message{Role: "user", Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	if !s.Started() {
		t.Fatal("session not started after its first message")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(sessionPath(t, id))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var kinds []string
	for scanner.Scan() {
		var e event
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, e.Kind)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"session", "note", "note", "message"}
	if len(kinds) != len(want) {
		t.Fatalf("event kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("event kinds = %v, want %v", kinds, want)
		}
	}

	reopened, messages, err := Open(id, root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if len(messages) != 1 || messages[0].Role != "user" || messages[0].Content != "hello" {
		t.Fatalf("recovered messages = %#v", messages)
	}
}
