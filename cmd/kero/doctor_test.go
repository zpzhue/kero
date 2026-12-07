package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"kero/internal/provider"
)

func TestDoctorUsesOnlySyntheticRequests(t *testing.T) {
	var chats atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"test"}]}`)
		case "/v1/chat/completions":
			var req struct {
				Messages []provider.Message
				Tools    []provider.Tool
				Stream   bool
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if !req.Stream || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
				t.Errorf("unexpected probe request: %+v", req)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if chats.Add(1) == 1 {
				if len(req.Tools) != 0 || req.Messages[0].Content != "Reply with the single word READY." {
					t.Errorf("unexpected text probe: %+v", req)
				}
				fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"READY"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			} else {
				if len(req.Tools) != 1 || req.Tools[0].Function.Name != doctorEcho {
					t.Errorf("unexpected tool probe: %+v", req.Tools)
				}
				fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"doctor1","type":"function","function":{"name":"kero_doctor_echo","arguments":"{\"value\":\"kero-doctor\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	configureHeadlessTest(t, server.URL+"/v1")
	var out bytes.Buffer
	if err := runDoctor(context.Background(), nil, &out); err != nil {
		t.Fatalf("doctor: %v\n%s", err, &out)
	}
	for _, want := range []string{"configured model ID is listed", "complete text reply", "not executed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q: %s", want, &out)
		}
	}
	if chats.Load() != 2 {
		t.Fatalf("unexpected follow-up request after checking tool arguments: %d", chats.Load())
	}
}

func TestDoctorReportsStatusWithoutServerBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "private provider details", http.StatusUnauthorized)
	}))
	defer server.Close()
	configureHeadlessTest(t, server.URL)
	var out bytes.Buffer
	err := runDoctor(context.Background(), nil, &out)
	if err == nil || !strings.Contains(out.String(), "HTTP 401") || strings.Contains(out.String(), "private provider details") {
		t.Fatalf("doctor output %q, error %v", out.String(), err)
	}
}
