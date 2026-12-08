package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

func TestRetryDoesNotRepeatAnExecutedTool(t *testing.T) {
	useTempConfigHome(t)
	root := t.TempDir()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1, 3:
			w.WriteHeader(503)
		case 2:
			fmt.Fprint(w, encodeToolCalls(runCommandCall(0, "check", "echo checked")))
		default:
			fmt.Fprint(w, encodeStop("done"))
		}
	}))
	defer server.Close()
	s, msg, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := Runner{Root: root, Session: s, Messages: msg, Permission: "auto", Client: provider.Client{BaseURL: server.URL, Model: "mock"}, Window: 32768}
	outcomes := 0
	err = r.Send(context.Background(), "run a simple check", func(e Event) {
		if e.Kind == EventToolResult && e.Outcome.State == tools.CommandPassed {
			outcomes++
		}
	}, nil)
	if err != nil || outcomes != 1 || r.Metrics.ModelRetries != 2 || r.Metrics.ModelRequests != 4 {
		t.Fatalf("unexpected retry state: tools=%d metrics=%+v err=%v", outcomes, r.Metrics, err)
	}
}

func TestIncompleteStreamWithVisibleTextDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"already visible\"}}]}\n\n")
	}))
	defer server.Close()
	r := Runner{}
	c := provider.Client{BaseURL: server.URL, Model: "mock"}
	_, err := r.chatTurn(context.Background(), &c, nil, nil, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "before completion") || calls.Load() != 1 || r.Metrics.ModelRetries != 0 {
		t.Fatalf("visible stream was silently retried: %v, metrics=%+v", err, r.Metrics)
	}
}

func TestLongRetryAfterDoesNotHoldTurn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(429)
	}))
	defer server.Close()
	r := Runner{}
	c := provider.Client{BaseURL: server.URL, Model: "mock"}
	_, err := r.chatTurn(context.Background(), &c, nil, nil, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") || r.Metrics.ModelRequests != 1 {
		t.Fatalf("long rate-limit response: %v, metrics=%+v", err, r.Metrics)
	}
}
