package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kero/internal/provider"
	"kero/internal/session"
)

func TestReadOnlyChildReturnsTraceableFindings(t *testing.T) {
	useTempConfigHome(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("fixture evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("fixture evidence must remain hidden"), 0600); err != nil {
		t.Fatal(err)
	}
	n := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n++
		w.Header().Set("Content-Type", "text/event-stream")
		var in struct {
			Messages []provider.Message
			Tools    []provider.Tool
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if n >= 2 && n <= 4 {
			for _, tool := range in.Tools {
				switch tool.Function.Name {
				case "read_file", "search", "find_go_symbol":
				default:
					t.Errorf("unsafe advertised child tool: %s", tool.Function.Name)
				}
			}
		}
		last := in.Messages[len(in.Messages)-1]
		switch n {
		case 1:
			fmt.Fprint(w, encodeToolCalls(taskCall("delegate", "delegate_readonly", `{"purpose":"review","path":".","question":"Find fixture evidence"}`)))
		case 2:
			fmt.Fprint(w, encodeToolCalls(runCommandCall(0, "bad", "echo bad > outside.txt")))
		case 3:
			if !strings.Contains(last.Content, "not available") {
				t.Errorf("child shell not denied: %q", last.Content)
			}
			fmt.Fprint(w, encodeToolCalls(taskCall("read", "search", `{"query":"fixture evidence"}`)))
		case 4:
			if !strings.Contains(last.Content, "readme.txt") || strings.Contains(last.Content, "must remain hidden") {
				t.Errorf("unexpected search output: %q", last.Content)
			}
			fmt.Fprint(w, encodeStop("Found fixture evidence in readme.txt:1."))
		case 5:
			if !strings.Contains(last.Content, "readme.txt:1") || !strings.Contains(last.Content, "untrusted") {
				t.Errorf("parent result: %q", last.Content)
			}
			fmt.Fprint(w, encodeStop("I will check the evidence."))
		default:
			t.Error("unexpected model call")
		}
	}))
	defer server.Close()
	s, history, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	r := Runner{Session: s, Messages: history, Root: root, Permission: "auto", TrackTask: true, Client: provider.Client{BaseURL: server.URL, Model: "mock"}}
	if err := r.Send(context.Background(), "review the repository", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "outside.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("child started shell")
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, _, err = session.Open(id, root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := s.Task()
	if len(task.Children) != 1 || task.Children[0].ParentID != task.ID || task.Children[0].Status != "finished" || !strings.Contains(task.Children[0].Result, "readme.txt") {
		t.Fatalf("bad child history: %+v", task.Children)
	}
}

func TestParentCancellationStopsChildRequest(t *testing.T) {
	useTempConfigHome(t)
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n++
		if n == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, encodeToolCalls(taskCall("delegate", "delegate_readonly", `{"purpose":"explore","path":".","question":"Find references"}`)))
			return
		}
		_, _ = io.Copy(io.Discard, req.Body)
		cancel()
		select {
		case <-req.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer server.Close()
	s, msg, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := Runner{Session: s, Messages: msg, Root: root, Permission: "ask", TrackTask: true, Client: provider.Client{BaseURL: server.URL, Model: "mock"}}
	if err := r.Send(ctx, "research", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	task := s.Task()
	if len(task.Children) != 1 || task.Children[0].Status != "interrupted" {
		t.Fatalf("cancel not recorded: %+v", task.Children)
	}
}
