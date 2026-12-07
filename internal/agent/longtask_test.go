package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"kero/internal/contextbudget"
	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

func useTempConfigHome(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", t.TempDir())
	case "darwin":
		t.Setenv("HOME", t.TempDir())
	default:
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
}

func encodeToolCalls(calls ...map[string]any) string {
	data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"index": 0, "delta": map[string]any{"tool_calls": calls}, "finish_reason": "tool_calls",
	}}})
	return fmt.Sprintf("data: %s\n\ndata: [DONE]\n\n", data)
}

func runCommandCall(index int, id, command string) map[string]any {
	arguments, _ := json.Marshal(map[string]string{"command": command})
	return map[string]any{"index": index, "id": id, "type": "function", "function": map[string]string{"name": "run_command", "arguments": string(arguments)}}
}

func encodeStop(content string) string {
	data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"index": 0, "delta": map[string]any{"content": content}, "finish_reason": "stop",
	}}})
	return fmt.Sprintf("data: %s\n\ndata: [DONE]\n\n", data)
}

func verboseCommand(tail string, exitCode int) string {
	return fmt.Sprintf(`awk 'BEGIN { for (i = 0; i < 3000; i++) print "noise line " i }'; echo "fatal: %s"; exit %d`, tail, exitCode)
}

func TestSendShortensVerboseToolFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("verbose shell failure requires a POSIX shell")
	}
	useTempConfigHome(t)
	root := t.TempDir()
	var requests int
	var outbound []provider.Message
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
		if requests == 1 {
			fmt.Fprint(w, encodeToolCalls(runCommandCall(0, "call-1", verboseCommand("tail failure", 3))))
			return
		}
		outbound = body.Messages
		fmt.Fprint(w, encodeStop("done"))
	}))
	defer server.Close()

	s, messages, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	runner := Runner{Session: s, Workspace: new(tools.Workspace), Root: root, Permission: "auto", Client: provider.Client{BaseURL: server.URL, Model: "test"}, Window: 8192, Messages: messages}
	shortenedNotices := 0
	err = runner.Send(context.Background(), "run the verbose check", func(event Event) {
		if event.Kind == EventNotice && strings.Contains(event.Text, "Shortened 1 verbose tool result") {
			shortenedNotices++
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 || shortenedNotices != 1 {
		t.Fatalf("requests=%d shortened notices=%d", requests, shortenedNotices)
	}
	if outbound[0].Role != "system" || len(outbound)-1 > len(runner.Messages) {
		t.Fatalf("outbound has %d messages, saved history has %d", len(outbound), len(runner.Messages))
	}
	for i := 1; i < len(outbound); i++ {
		if saved := runner.Messages[i-1]; outbound[i].Role != saved.Role || outbound[i].ToolCallID != saved.ToolCallID {
			t.Fatalf("outbound message %d does not match saved history: %#v", i, outbound[i])
		}
	}
	if _, _, err := contextbudget.Prepare(outbound, nil, contextbudget.Limits{MaxWindow: 1 << 20}); err != nil {
		t.Fatalf("invalid outbound protocol: %v", err)
	}
	var durable provider.Message
	for _, message := range runner.Messages {
		if message.Role == "tool" {
			durable = message
		}
	}
	if durable.Role != "tool" || len(durable.Content) < 30000 || !strings.Contains(durable.Content, "fatal: tail failure") || !strings.Contains(durable.Content, "Error: exit status 3") {
		t.Fatalf("saved tool result is not the full failure: %d bytes", len(durable.Content))
	}
	sent := outbound[len(outbound)-1]
	if sent.Role != "tool" || sent.ToolCallID != "call-1" || sent.ToolCallID != outbound[len(outbound)-2].ToolCalls[0].ID {
		t.Fatalf("outbound tool result changed shape: %#v", sent)
	}
	if !strings.HasPrefix(sent.Content, "noise line 0") || !strings.Contains(sent.Content, "bytes omitted") || !strings.Contains(sent.Content, "fatal: tail failure") || !strings.Contains(sent.Content, "Error: exit status 3") {
		t.Fatalf("outbound tool result lost evidence: %q", sent.Content)
	}
	if len(sent.Content) >= len(durable.Content) {
		t.Fatalf("outbound tool result was not shortened: %d bytes", len(sent.Content))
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
	var savedDurable provider.Message
	for _, message := range saved {
		if message.Role == "tool" {
			savedDurable = message
		}
	}
	if savedDurable.Content != durable.Content {
		t.Fatal("durable log lost the original tool result")
	}
}

func TestSendShortensSeveralVerboseToolFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("verbose shell failure requires a POSIX shell")
	}
	useTempConfigHome(t)
	root := t.TempDir()
	type round struct {
		id, tail string
		code     int
	}
	rounds := []round{
		{"call-a", "first failure", 2},
		{"call-c", "second failure", 4},
		{"call-d", "third failure", 5},
	}
	var requests int
	var outbound [][]provider.Message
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
		switch requests {
		case 1:
			fmt.Fprint(w, encodeToolCalls(
				runCommandCall(0, rounds[0].id, verboseCommand(rounds[0].tail, rounds[0].code)),
				runCommandCall(1, rounds[1].id, verboseCommand(rounds[1].tail, rounds[1].code)),
			))
		case 2:
			outbound = append(outbound, body.Messages)
			fmt.Fprint(w, encodeToolCalls(runCommandCall(0, rounds[2].id, verboseCommand(rounds[2].tail, rounds[2].code))))
		default:
			outbound = append(outbound, body.Messages)
			fmt.Fprint(w, encodeStop("done"))
		}
	}))
	defer server.Close()

	s, messages, err := session.Open("", root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runner := Runner{Session: s, Workspace: new(tools.Workspace), Root: root, Permission: "auto", Client: provider.Client{BaseURL: server.URL, Model: "test"}, Window: 8192, Messages: messages}
	shortenedNotices := 0
	err = runner.Send(context.Background(), "run the verbose checks", func(event Event) {
		if event.Kind == EventNotice && strings.Contains(event.Text, "verbose tool result") {
			shortenedNotices++
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 3 || len(outbound) != 2 || shortenedNotices != 2 {
		t.Fatalf("requests=%d captured=%d shortened notices=%d", requests, len(outbound), shortenedNotices)
	}
	for _, sent := range outbound {
		if _, _, err := contextbudget.Prepare(sent, nil, contextbudget.Limits{MaxWindow: 1 << 20}); err != nil {
			t.Fatalf("invalid outbound protocol: %v", err)
		}
	}
	last := outbound[len(outbound)-1]
	var results []provider.Message
	for _, message := range last {
		if message.Role == "tool" {
			results = append(results, message)
		}
	}
	if len(results) != len(rounds) {
		t.Fatalf("model received %d tool results, want %d", len(results), len(rounds))
	}
	for i, result := range results {
		want := rounds[i]
		if result.ToolCallID != want.id || !strings.Contains(result.Content, "bytes omitted") || !strings.Contains(result.Content, fmt.Sprintf("fatal: %s", want.tail)) || !strings.Contains(result.Content, fmt.Sprintf("Error: exit status %d", want.code)) {
			t.Fatalf("tool result %d lost evidence: %q", i, result.Content)
		}
	}
	savedTools := 0
	for _, message := range runner.Messages {
		if message.Role != "tool" {
			continue
		}
		savedTools++
		if len(message.Content) < 30000 || !strings.Contains(message.Content, "fatal: ") || !strings.Contains(message.Content, "Error: exit status") {
			t.Fatalf("saved tool result %d is not the full failure: %d bytes", savedTools, len(message.Content))
		}
	}
	if savedTools != len(rounds) {
		t.Fatalf("saved %d tool results, want %d", savedTools, len(rounds))
	}
}
