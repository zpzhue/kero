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

	"kero/internal/config"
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

func TestChildGetsScopedPathsAndReservedSummaryRound(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("scoped evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	n := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		var req struct {
			Messages []provider.Message
			Tools    []provider.Tool
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		sys := req.Messages[0].Content
		if !strings.Contains(sys, `"internal/sub"`) || !strings.Contains(sys, "scope prefix removed") {
			t.Error("missing explicit scope-relative path instructions")
		}
		if n == childMaxRequests {
			if len(req.Tools) != 0 || !strings.Contains(sys, "Finish now") || !strings.Contains(req.Messages[len(req.Messages)-1].Content, "scoped evidence") {
				t.Error("last round must be tool-free and include observed evidence")
			}
			fmt.Fprint(w, encodeStop("note.txt:1 verified"))
			return
		}
		if len(req.Tools) == 0 {
			t.Error("tools unavailable before the summary round")
		}
		fmt.Fprint(w, encodeToolCalls(taskCall(fmt.Sprintf("read-%d", n), "read_file", `{"path":"note.txt"}`)))
	}))
	defer server.Close()
	r := Runner{Client: provider.Client{BaseURL: server.URL, Model: "mock"}, Window: 32768}
	got, err := r.childLoop(context.Background(), root, "review", "Read internal/sub/note.txt", "id", "internal/sub")
	if err != nil || got != "note.txt:1 verified" || n != childMaxRequests {
		t.Fatalf("summary round failed: %q (%v), requests=%d", got, err, n)
	}
}

func TestChildOversizedBatchKeepsEvidenceWithoutExtraReads(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("observed evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	n := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		var req struct {
			Messages []provider.Message
			Tools    []provider.Tool
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			batch := make([]map[string]any, 0, childMaxTools+2)
			for i := range childMaxTools + 2 {
				c := taskCall(fmt.Sprintf("read-%d", i), "read_file", `{"path":"note.txt"}`)
				c["index"] = i
				batch = append(batch, c)
			}
			fmt.Fprint(w, encodeToolCalls(batch...))
			return
		}
		observed, skipped := 0, 0
		for _, m := range req.Messages {
			if m.Role != "tool" {
				continue
			}
			if strings.Contains(m.Content, "observed evidence") {
				observed++
			}
			if strings.Contains(m.Content, "did not run") {
				skipped++
			}
		}
		if len(req.Tools) != 0 || observed != childMaxTools || skipped != 2 {
			t.Errorf("budget summary received tools=%d observed=%d skipped=%d", len(req.Tools), observed, skipped)
		}
		fmt.Fprint(w, encodeStop("Observed the readable evidence; two reads were skipped."))
	}))
	defer server.Close()
	r := Runner{Client: provider.Client{BaseURL: server.URL, Model: "mock"}, Window: 32768}
	got, err := r.childLoop(context.Background(), root, "review", "Read note", "id", ".")
	if err != nil || !strings.Contains(got, "skipped") || n != 2 {
		t.Fatalf("could not summarize bounded batch: %q (%v), requests=%d", got, err, n)
	}
}

func TestChildReviewCanUseAnExplicitAlternateModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model != "review-fixture" {
			t.Errorf("wanted review profile model, got %q", req.Model)
		}
		fmt.Fprint(w, encodeStop("reviewed"))
	}))
	defer server.Close()
	r := Runner{Client: provider.Client{BaseURL: "http://127.0.0.1:1", Model: "main"}, ReviewProfile: &config.Profile{BaseURL: server.URL, Model: "review-fixture", ContextTokens: 32768}}
	answer, err := r.childLoop(context.Background(), t.TempDir(), "review", "fixture", "child", ".")
	if err != nil || answer != "reviewed" {
		t.Fatalf("alternate review did not run: %q %v", answer, err)
	}
}
