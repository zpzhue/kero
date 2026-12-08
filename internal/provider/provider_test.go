package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatAssemblesFragmentedToolCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected request: %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello\",\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"a.go\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	var text strings.Builder
	c := Client{BaseURL: server.URL + "/v1", Model: "test", APIKey: "secret"}
	m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "read"}}, nil, func(s string) { text.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if text.String() != "Hello" || len(m.ToolCalls) != 1 || m.ToolCalls[0].Function.Arguments != "{\"path\":\"a.go\"}" || m.ToolCalls[0].ID != "c1" {
		t.Fatalf("unexpected response: %#v", m)
	}
}

func TestChatRejectsBrokenStreamWithoutCompletion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n")
	}))
	defer server.Close()
	var text strings.Builder
	c := Client{BaseURL: server.URL + "/v1", Model: "test", APIKey: "secret"}
	m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, func(s string) { text.WriteString(s) })
	if err == nil || !strings.Contains(err.Error(), "ended before completion") {
		t.Fatalf("Chat() error = %v, want end-of-stream error", err)
	}
	if text.String() != "partial" {
		t.Fatalf("streamed text = %q, want the received fragment", text.String())
	}
	if m.Content != "" || len(m.ToolCalls) != 0 {
		t.Fatalf("Chat() returned a partial message: %#v", m)
	}
}

func TestChatReportsServerStreamError(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"error event", "event: error\ndata: {\"message\":\"overloaded\"}\n\n"},
		{"error payload", "data: {\"error\":{\"message\":\"model unavailable\"}}\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"start\"}}]}\n\n"+tc.body)
			}))
			defer server.Close()
			c := Client{BaseURL: server.URL + "/v1", Model: "test"}
			m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "chat stream error") {
				t.Fatalf("Chat() error = %v, want stream error", err)
			}
			if len(m.ToolCalls) != 0 {
				t.Fatalf("Chat() returned tool calls after a stream error: %#v", m)
			}
		})
	}
}

func TestChatReportsHTTPStatusError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "{\"error\":{\"message\":\"invalid api key\"}}", http.StatusUnauthorized)
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL + "/v1", Model: "test"}
	_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil)
	var status *StatusError
	if !errors.As(err, &status) || status.Code != 401 || !strings.Contains(err.Error(), "HTTP 401") || strings.Contains(err.Error(), "invalid api key") {
		t.Fatalf("Chat() error = %v, want safe HTTP status without endpoint body", err)
	}
}

func TestChatRejectsToolCallTruncatedAtOutputLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"run_command\",\"arguments\":\"{\\\"command\\\":\\\"go test\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL + "/v1", Model: "test"}
	m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "test"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "output limit") {
		t.Fatalf("Chat() error = %v, want output-limit error", err)
	}
	if len(m.ToolCalls) != 0 {
		t.Fatalf("Chat() returned an incomplete tool call: %#v", m.ToolCalls)
	}
}

func TestChatRejectsIncompleteToolArgumentsAtDone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"a\"}}]}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL + "/v1", Model: "test"}
	m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "read"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "incomplete tool call") {
		t.Fatalf("Chat() error = %v, want incomplete-tool-call error", err)
	}
	if len(m.ToolCalls) != 0 {
		t.Fatalf("Chat() returned an incomplete tool call: %#v", m.ToolCalls)
	}
}

func TestChatAcceptsDoneWithoutFinishReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}]}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	c := Client{BaseURL: server.URL + "/v1", Model: "test"}
	m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "read"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ToolCalls) != 1 || m.ToolCalls[0].Function.Name != "read_file" || m.ToolCalls[0].Function.Arguments != "{\"path\":\"a.go\"}" {
		t.Fatalf("unexpected response: %#v", m)
	}
}

func TestChatRejectsTextOnlyOutputLimit(t *testing.T) {
	client := serveChatStream(t, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n"+
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
	var text strings.Builder
	m, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, func(s string) { text.WriteString(s) })
	if err == nil || !strings.Contains(err.Error(), "output limit") {
		t.Fatalf("Chat() error = %v, want output-limit error", err)
	}
	if text.String() != "partial" {
		t.Fatalf("streamed text = %q, want the received fragment", text.String())
	}
	if m.Content != "" || len(m.ToolCalls) != 0 {
		t.Fatalf("Chat() returned a partial reply: %#v", m)
	}
}

func TestChatRejectsContentFilteredReply(t *testing.T) {
	client := serveChatStream(t, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\",\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{}\"}}]}}]}\n\n"+
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\ndata: [DONE]\n\n")
	m, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "content filtering") {
		t.Fatalf("Chat() error = %v, want content-filter error", err)
	}
	if m.Content != "" || len(m.ToolCalls) != 0 {
		t.Fatalf("Chat() returned a filtered reply: %#v", m)
	}
}

func TestChatRejectsIncompleteToolCalls(t *testing.T) {
	cases := []struct {
		name      string
		id        string
		function  string
		arguments string
		want      string
	}{
		{"missing id", "", "read_file", `{}`, "missing call ID"},
		{"missing name", "c1", "", `{}`, "missing function name"},
		{"missing arguments", "c1", "read_file", "", "arguments must be a JSON object"},
		{"null arguments", "c1", "read_file", "null", "arguments must be a JSON object"},
		{"scalar arguments", "c1", "read_file", `"a.go"`, "arguments must be a JSON object"},
		{"number arguments", "c1", "read_file", `42`, "arguments must be a JSON object"},
		{"array arguments", "c1", "read_file", `[]`, "arguments must be a JSON object"},
		{"truncated arguments", "c1", "read_file", `{"path":"a`, "arguments must be a JSON object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := serveChatStream(t, toolCallStream(tc.id, tc.function, tc.arguments, "tool_calls"))
			m, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "read"}}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Chat() error = %v, want %q", err, tc.want)
			}
			if m.Content != "" || len(m.ToolCalls) != 0 {
				t.Fatalf("Chat() returned a call on error: %#v", m)
			}
		})
	}
}

func TestChatAcceptsEmptyObjectArguments(t *testing.T) {
	client := serveChatStream(t, toolCallStream("c1", "list_files", `{}`, "tool_calls"))
	m, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "list"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ToolCalls) != 1 || m.ToolCalls[0].ID != "c1" || m.ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("unexpected response: %#v", m)
	}
}

func TestChatRejectsIncompleteFinishBeforeLaterStop(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		want   string
	}{
		{"content filter", "content_filter", "content filtering"},
		{"output limit", "length", "output limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.TrimSuffix(toolCallStream("c1", "read_file", `{"path":"a.go"}`, ""), "data: [DONE]\n\n") +
				sseFinish(tc.reason) + sseFinish("stop") + "data: [DONE]\n\n"
			client := serveChatStream(t, body)
			m, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "read"}}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Chat() error = %v, want %q", err, tc.want)
			}
			if m.Content != "" || len(m.ToolCalls) != 0 {
				t.Fatalf("Chat() returned a reply after an incomplete finish: %#v", m)
			}
		})
	}
}

func TestChatRejectsToolArgumentsWithLeadingNonbreakingSpace(t *testing.T) {
	client := serveChatStream(t, toolCallStream("c1", "read_file", "\u00a0{}", "tool_calls"))
	m, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "read"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "arguments must be a JSON object") {
		t.Fatalf("Chat() error = %v, want argument-object error", err)
	}
	if len(m.ToolCalls) != 0 {
		t.Fatalf("Chat() returned a call with non-JSON whitespace: %#v", m.ToolCalls)
	}
}

func TestChatAcceptsASCIIWhitespaceObjectArguments(t *testing.T) {
	const raw = " \t\r\n{}\r\n "
	client := serveChatStream(t, toolCallStream("c1", "list_files", raw, "tool_calls"))
	m, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "list"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ToolCalls) != 1 || m.ToolCalls[0].Function.Arguments != raw {
		t.Fatalf("unexpected response: %#v", m)
	}
}

func serveChatStream(t *testing.T, body string) Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return Client{BaseURL: server.URL + "/v1", Model: "test"}
}

func toolCallStream(id, function, arguments, finish string) string {
	chunk, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0,
				"id":    id,
				"type":  "function",
				"function": map[string]any{
					"name":      function,
					"arguments": arguments,
				},
			}}},
			"finish_reason": finish,
		}},
	})
	if err != nil {
		panic(err)
	}
	return "data: " + string(chunk) + "\n\ndata: [DONE]\n\n"
}

func sseFinish(reason string) string {
	chunk, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": reason,
		}},
	})
	if err != nil {
		panic(err)
	}
	return "data: " + string(chunk) + "\n\n"
}
