package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNonStreamingChat(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		valid      bool
	}{
		{"text", `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ready"}}]}`, true},
		{"tool", `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"t","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]}}]}`, true},
		{"bad args", `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"partial","tool_calls":[{"id":"t","type":"function","function":{"name":"read_file","arguments":"["}}]}}]}`, false},
		{"limited", `{"choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":"incomplete"}}]}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Stream *bool }
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.Stream == nil || *body.Stream || r.Header.Get("Accept") != "application/json" {
					t.Error("expected explicit JSON request")
				}
				fmt.Fprint(w, tt.body)
			}))
			defer server.Close()
			c := Client{BaseURL: server.URL, Model: "fixture", NonStreaming: true}
			var text strings.Builder
			msg, err := c.Chat(context.Background(), nil, nil, func(s string) { text.WriteString(s) })
			if tt.valid {
				if err != nil || msg.Role != "assistant" || text.String() != msg.Content {
					t.Fatalf("response=%+v err=%v", msg, err)
				}
			} else if err == nil || len(msg.ToolCalls) > 0 || text.Len() > 0 {
				t.Fatalf("invalid response leaked: %+v err=%v text=%s", msg, err, text.String())
			}
		})
	}
}
