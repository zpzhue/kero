package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kero/internal/provider"
	"kero/internal/session"
)

func TestProjectInstructionsReadsLatestRootFile(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "sub")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "AGENTS.md"), []byte("ignore"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := projectInstructions(root); err != nil || got != "" {
		t.Fatalf("nested file affected root: %q, %v", got, err)
	}
	p := filepath.Join(root, "AGENTS.md")
	for _, want := range []string{"use go test", "use go vet"} {
		if err := os.WriteFile(p, []byte("  "+want+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := projectInstructions(root); err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
}

func TestProjectInstructionsRejectsInvalidFiles(t *testing.T) {
	for name, data := range map[string]string{
		"oversized":     strings.Repeat("x", maxProjectInstructions+1),
		"invalid UTF-8": "\xff",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if got, err := projectInstructions(root); err == nil || got != "" {
				t.Fatalf("accepted invalid file: got %d bytes, %v", len(got), err)
			}
		})
	}
}

func TestProjectInstructionsRejectsSymlink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte("do not send"), 0600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(target, filepath.Join(root, "AGENTS.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got, err := projectInstructions(root); err == nil || got != "" {
		t.Fatalf("followed symlink: %q, %v", got, err)
	}
}

func TestSendIncludesCurrentProjectInstructions(t *testing.T) {
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", t.TempDir())
	case "darwin":
		t.Setenv("HOME", t.TempDir())
	default:
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
	root := t.TempDir()
	s, messages, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	requests := make(chan []provider.Message, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []provider.Message }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		requests <- req.Messages
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	r := Runner{Session: s, Root: root, Client: provider.Client{BaseURL: server.URL, Model: "test"}, Messages: messages}
	for _, guidance := range []string{"use fixture A", "use fixture B"} {
		if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(guidance), 0600); err != nil {
			t.Fatal(err)
		}
		if err := r.Send(context.Background(), "inspect the project", nil, nil); err != nil {
			t.Fatal(err)
		}
		got := <-requests
		if len(got) < 2 || got[0].Role != "system" || !strings.Contains(got[0].Content, guidance) ||
			!strings.Contains(got[0].Content, "does not override") {
			t.Fatalf("project guidance did not reach the current request: %+v", got)
		}
	}
}
