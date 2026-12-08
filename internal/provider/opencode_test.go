package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenCodeGoHeaders(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://opencode.ai/inference/go/openai/v1", true},
		{"https://opencode.ai/inference/go/v1", true},
		{"https://opencode.ai/zen/go/v1", true},
		{"https://opencode.ai/inference/openai/v1", false},
		{"https://opencode.ai.evil.invalid/inference/go/openai/v1", false},
		{"http://opencode.ai/inference/go/openai/v1", false},
		{"https://opencode.ai:444/inference/go/openai/v1", false},
		{"https://api.example.test/v1", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			for _, id := range []string{"session-1", "session-1", "session-2"} {
				c := Client{BaseURL: tc.url, Model: "fixture", SessionID: id, NonStreaming: true, HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					want := ""
					if tc.want {
						want = id
					}
					if got := req.Header.Get("x-opencode-session"); got != want {
						t.Errorf("session=%q, want %q", got, want)
					}
					if got := req.Header.Get("User-Agent"); got != "Kero" {
						t.Errorf("User-Agent=%q", got)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ready"}}]}`))}, nil
				})}}
				if _, err := c.Chat(context.Background(), nil, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestOpenCodeGoDoesNotForwardCredentialsOnRedirect(t *testing.T) {
	for _, target := range []string{"https://api.example.test/v1/chat/completions", "https://opencode.ai/inference/openai/v1/chat/completions"} {
		t.Run(target, func(t *testing.T) {
			n := 0
			c := Client{BaseURL: "https://opencode.ai/inference/go/openai/v1", Model: "fixture", APIKey: "test", HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n++
				if n > 1 {
					t.Fatal("redirect was followed")
				}
				if r.Header.Get("x-opencode-session") == "" {
					t.Fatal("missing fallback conversation ID")
				}
				return &http.Response{StatusCode: 307, Header: http.Header{"Location": {target}}, Body: io.NopCloser(strings.NewReader("unexpected body"))}, nil
			})}}
			_, err := c.Chat(context.Background(), nil, nil, nil)
			var status *StatusError
			if !errors.As(err, &status) || status.Code != 307 {
				t.Fatalf("want HTTP 307 without following the redirect, got %v", err)
			}
		})
	}
}

func TestStreamingToolCallRepeatedMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, id1, id2, type2, wantID string
		fail                          bool
	}{
		{"repeated ID and type", "call_1", "call_1", "function", "call_1", false},
		{"type only", "call_1", "", "function", "call_1", false},
		{"split ID", "call_", "1", "function", "call_1", false},
		{"unknown type", "call_1", "", "custom", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := fmt.Sprintf(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`, tc.id1)
			second := fmt.Sprintf(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":%q,"type":%q,"function":{"arguments":"\"a.go\"}"}}]},"finish_reason":"tool_calls"}]}`, tc.id2, tc.type2)
			c := serveChatStream(t, "data: "+first+"\n\ndata: "+second+"\n\ndata: [DONE]\n\n")
			m, err := c.Chat(context.Background(), nil, nil, nil)
			if tc.fail {
				if err == nil || len(m.ToolCalls) != 0 {
					t.Fatalf("unsupported call should not be returned: %#v, %v", m, err)
				}
				return
			}
			if err != nil || len(m.ToolCalls) != 1 || m.ToolCalls[0].ID != tc.wantID || m.ToolCalls[0].Type != "function" || m.ToolCalls[0].Function.Arguments != `{"path":"a.go"}` {
				t.Fatalf("incorrect assembled call: %#v, %v", m, err)
			}
		})
	}
}
