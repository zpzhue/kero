package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kero/internal/config"
	"kero/internal/provider"
)

func configureHeadlessTest(t *testing.T, url string) {
	t.Helper()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", t.TempDir())
	case "darwin":
		t.Setenv("HOME", t.TempDir())
	default:
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
	if err := config.Save(config.Config{BaseURL: url, Model: "test", Permission: "auto"}); err != nil {
		t.Fatal(err)
	}
}

func TestHeadlessJSONLStaysReadOnlyWithAutoConfig(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools    []provider.Tool
			Messages []provider.Message
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Tools) != 4 {
			t.Errorf("expected read-only tools; got %+v", req.Tools)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"run_command","arguments":"{\"command\":\"echo bad > note.txt\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		if calls.Load() != 2 {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Role != "tool" || !strings.Contains(last.Content, "read-only plan mode") {
			t.Errorf("missing execution refusal: %+v", last)
		}
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"planned"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	configureHeadlessTest(t, server.URL)
	root := t.TempDir()
	var out bytes.Buffer
	if err := runHeadless(context.Background(), []string{"--format", "jsonl", "describe changes"}, root, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "note.txt")); !os.IsNotExist(err) {
		t.Fatalf("command wrote a file: %v", err)
	}
	decoder := json.NewDecoder(&out)
	var events []string
	for {
		var e runEvent
		err := decoder.Decode(&e)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, e.Type)
	}
	if got := strings.Join(events, ","); got != "start,tool_start,tool_result,text,done" {
		t.Fatalf("unexpected event sequence: %s", got)
	}
}

func TestHeadlessBadOptionsFailBeforeSetup(t *testing.T) {
	for _, args := range [][]string{{}, {"--format", "xml", "yes"}, {"--timeout", "0s", "yes"}} {
		if err := runHeadless(context.Background(), args, t.TempDir(), io.Discard); err == nil {
			t.Fatalf("accepted invalid arguments: %q", args)
		}
	}
}

func TestHeadlessHelpDoesNotNeedConfiguration(t *testing.T) {
	var out bytes.Buffer
	if err := runHeadless(context.Background(), []string{"--help"}, t.TempDir(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Usage: kero run") {
		t.Fatalf("missing usage: %s", out.String())
	}
}

func TestHeadlessJSONLV1ReportsMachineReadableResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	configureHeadlessTest(t, server.URL)
	var buf bytes.Buffer
	root := t.TempDir()
	if err := runHeadless(context.Background(), []string{"--format", "jsonl-v1", "inspect fixture"}, root, &buf); err != nil {
		t.Fatal(err)
	}
	var last runEvent
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if err := json.Unmarshal([]byte(line), &last); err != nil {
			t.Fatal(err)
		}
	}
	if last.Type != "result" || last.Schema != 1 || last.Status != "succeeded" || last.Metrics == nil || last.Metrics.Requests != 1 {
		t.Fatalf("wrong script result: %+v", last)
	}
}

func TestHeadlessJSONLV1DistinguishesFailedCanceledAndTimedOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer server.Close()
	configureHeadlessTest(t, server.URL)
	canceled, stop := context.WithCancel(context.Background())
	stop()
	deadline, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	for _, c := range []struct {
		ctx  context.Context
		want string
	}{{context.Background(), "failed"}, {canceled, "canceled"}, {deadline, "timed_out"}} {
		var buf bytes.Buffer
		if err := runHeadless(c.ctx, []string{"--format", "jsonl-v1", "inspect fixture"}, t.TempDir(), &buf); err == nil {
			t.Fatalf("expected %s", c.want)
		}
		var last runEvent
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if err := json.Unmarshal([]byte(line), &last); err != nil {
				t.Fatal(err)
			}
		}
		if last.Type != "result" || last.Status != c.want {
			t.Fatalf("wanted %s, got %+v", c.want, last)
		}
	}
}
