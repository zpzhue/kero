package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kero/internal/config"
	"kero/internal/contextbudget"
	"kero/internal/modelinfo"
	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

func TestCommandOfExtractsRunCommand(t *testing.T) {
	cases := []struct {
		name string
		call provider.ToolCall
		want string
	}{
		{"plain", provider.ToolCall{Function: provider.FunctionCall{Name: "run_command", Arguments: `{"command":"go test ./..."}`}}, "go test ./..."},
		{"escaped", provider.ToolCall{Function: provider.FunctionCall{Name: "run_command", Arguments: `{"command":"echo \"hi\"\n"}`}}, "echo \"hi\"\n"},
		{"other tool", provider.ToolCall{Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"a"}`}}, ""},
		{"invalid json", provider.ToolCall{Function: provider.FunctionCall{Name: "run_command", Arguments: `nope`}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := commandOf(tc.call); got != tc.want {
				t.Fatalf("commandOf() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBudget(t *testing.T) {
	cases := []struct {
		name   string
		limits modelinfo.Limits
		want   contextbudget.Limits
	}{
		{"fallback", modelinfo.Limits{}, contextbudget.Limits{MaxWindow: modelinfo.DefaultWindow, ReserveOutput: modelinfo.DefaultWindow / 8}},
		{"output cap", modelinfo.Limits{Window: 8000, MaxOutput: 300}, contextbudget.Limits{MaxWindow: 8000, ReserveOutput: 300}},
		{"input cap", modelinfo.Limits{Window: 8000, MaxInput: 4000, MaxOutput: 300}, contextbudget.Limits{MaxWindow: 8000, ReserveOutput: 4000}},
		{"small window", modelinfo.Limits{Window: 1}, contextbudget.Limits{MaxWindow: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Budget(tc.limits); got != tc.want {
				t.Fatalf("Budget() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestTargetUsesConfiguredCredential(t *testing.T) {
	t.Setenv("KERO_TEST_DISCOVERY_KEY", "secret")
	profile := config.Profile{BaseURL: "https://example.com/v1", Model: "model", APIKeyEnv: "KERO_TEST_DISCOVERY_KEY"}
	target, ok := Target(profile)
	if !ok || target.BaseURL != profile.BaseURL || target.Model != profile.Model || target.KeyEnv != profile.APIKeyEnv || target.APIKey != "secret" {
		t.Fatal("Target did not preserve the discovery route and credential")
	}
	profile.APIKeyEnv = "KERO_TEST_DISCOVERY_MISSING_KEY"
	t.Setenv(profile.APIKeyEnv, "")
	if _, ok := Target(profile); ok {
		t.Fatal("Target accepted a missing configured credential")
	}
}

func TestLongToolLoopPreservesSession(t *testing.T) {
	for _, scenario := range []string{"complete", "cancel", "stalled"} {
		t.Run(scenario, func(t *testing.T) {
			switch runtime.GOOS {
			case "windows":
				t.Setenv("APPDATA", t.TempDir())
			case "darwin":
				t.Setenv("HOME", t.TempDir())
			default:
				t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			}
			root := t.TempDir()
			for i := 1; i <= 40; i++ {
				if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%d.txt", i)), []byte(fmt.Sprintf("content %d", i)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			requests := 0
			resumed := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests++
				var body struct {
					Messages []provider.Message `json:"messages"`
				}
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if requests > 1 && !resumed {
					last := body.Messages[len(body.Messages)-1]
					if last.Role != "tool" || last.ToolCallID != fmt.Sprintf("call%d", requests-1) || !strings.Contains(last.Content, "content") {
						t.Errorf("previous tool result missing: %#v", last)
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if !resumed && (requests <= 40 || scenario == "stalled") {
					file := requests
					if scenario == "stalled" {
						file = 1
					}
					fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call%d\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"%d.txt\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", requests, file)
				} else {
					fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"finished\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				}
			}))
			defer server.Close()
			s, messages, err := session.Open("", root)
			if err != nil {
				t.Fatal(err)
			}
			id := s.ID()
			runner := Runner{Session: s, Workspace: new(tools.Workspace), Root: root, Permission: "auto", Client: provider.Client{BaseURL: server.URL, Model: "test"}, Window: 65536, Messages: messages}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			noticed := false
			err = runner.Send(ctx, "work", func(event Event) {
				if event.Kind == EventNotice && strings.Contains(event.Text, "32 model requests") {
					noticed = true
				}
				if scenario == "cancel" && event.Kind == EventToolResult && requests == 35 {
					cancel()
				}
			}, nil)
			switch scenario {
			case "complete":
				if err != nil || requests != 41 || !noticed || runner.Messages[len(runner.Messages)-1].Content != "finished" {
					t.Fatalf("requests=%d notice=%v error=%v", requests, noticed, err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) || requests != 35 || !noticed {
					t.Fatalf("requests=%d notice=%v error=%v", requests, noticed, err)
				}
			case "stalled":
				if err == nil || !strings.Contains(err.Error(), "identical consecutive tool rounds") || requests != maxRepeatedToolRounds {
					t.Fatalf("requests=%d error=%v", requests, err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, saved, err := session.Open(id, root)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if len(saved) != len(runner.Messages) {
				t.Fatalf("saved %d messages, expected %d", len(saved), len(runner.Messages))
			}
			for i := range saved {
				a, _ := json.Marshal(saved[i])
				b, _ := json.Marshal(runner.Messages[i])
				if string(a) != string(b) {
					t.Fatalf("message %d differs after reopening", i)
				}
			}
			if scenario != "complete" {
				resumed = true
				runner.Session, runner.Messages = reopened, saved
				if err := runner.Send(context.Background(), "continue", nil, nil); err != nil {
					t.Fatalf("resume: %v", err)
				}
				if last := runner.Messages[len(runner.Messages)-1]; last.Content != "finished" {
					t.Fatalf("resume reply: %#v", last)
				}
			}
		})
	}
}

func TestIndependentToolCallsShareModelRound(t *testing.T) {
	for _, batched := range []bool{false, true} {
		t.Run(fmt.Sprintf("batched=%t", batched), func(t *testing.T) {
			switch runtime.GOOS {
			case "windows":
				t.Setenv("APPDATA", t.TempDir())
			case "darwin":
				t.Setenv("HOME", t.TempDir())
			default:
				t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			}
			root := t.TempDir()
			for _, name := range []string{"a.txt", "b.txt"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests++
				var body struct {
					Messages []provider.Message `json:"messages"`
				}
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if requests == 1 || (!batched && requests == 2) {
					calls := `{"index":0,"id":"a","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}`
					if requests == 2 {
						calls = `{"index":0,"id":"b","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b.txt\"}"}}`
					}
					if batched {
						calls += `,{"index":1,"id":"b","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b.txt\"}"}}`
					}
					fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[%s]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", calls)
					return
				}
				var found int
				for _, msg := range body.Messages {
					if msg.Role == "tool" && (msg.Content == "a.txt" || msg.Content == "b.txt") {
						found++
					}
				}
				if found != 2 {
					t.Errorf("model received %d tool results, want 2", found)
				}
				fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			s, messages, err := session.Open("", root)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			runner := Runner{Session: s, Workspace: new(tools.Workspace), Root: root, Permission: "auto", Client: provider.Client{BaseURL: server.URL, Model: "test"}, Window: 65536, Messages: messages}
			if err := runner.Send(context.Background(), "read both", nil, nil); err != nil {
				t.Fatal(err)
			}
			want := 3
			if batched {
				want = 2
			}
			if requests != want {
				t.Fatalf("requests = %d, want %d", requests, want)
			}
		})
	}
}

func TestManyDistinctCommandsAreNotStopped(t *testing.T) {
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", t.TempDir())
	case "darwin":
		t.Setenv("HOME", t.TempDir())
	default:
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
	root := t.TempDir()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			calls := make([]map[string]any, 16)
			for i := range calls {
				args, _ := json.Marshal(map[string]string{"command": fmt.Sprintf("echo evidence%d", i)})
				calls[i] = map[string]any{"index": i, "id": fmt.Sprintf("call%d", i), "type": "function", "function": map[string]string{"name": "run_command", "arguments": string(args)}}
			}
			data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": calls}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer server.Close()
	s, messages, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runner := Runner{Session: s, Workspace: new(tools.Workspace), Root: root, Permission: "auto", Client: provider.Client{BaseURL: server.URL, Model: "test"}, Window: 65536, Messages: messages}
	results, notices := 0, 0
	err = runner.Send(context.Background(), "run checks", func(e Event) {
		if e.Kind == EventToolResult {
			results++
		}
		if e.Kind == EventNotice && strings.Contains(e.Text, "16 shell commands") {
			notices++
		}
	}, nil)
	if err != nil || requests != 2 || results != 16 || notices != 1 {
		t.Fatalf("err=%v requests=%d results=%d notices=%d", err, requests, results, notices)
	}
}
