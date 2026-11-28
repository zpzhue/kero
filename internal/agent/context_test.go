package agent

import (
	"strings"
	"testing"

	"kero/internal/contextbudget"
	"kero/internal/provider"
)

func TestPrepareContextIncludesOmittedEvidenceWhenBudgetAllows(t *testing.T) {
	messages := []provider.Message{
		{Role: "system", Content: "Follow instructions."},
		{Role: "user", Content: "Keep the public API stable."},
		{Role: "assistant", Content: "Tests passed before the change."},
		{Role: "user", Content: strings.Repeat("old data ", 800)},
		{Role: "assistant", Content: "Old investigation."},
		{Role: "user", Content: "Continue."},
	}
	prepared, stats, err := prepareContext(messages, nil, contextbudget.Limits{MaxWindow: 4096})
	if err != nil {
		t.Fatal(err)
	}
	if stats.DroppedMessages == 0 {
		t.Fatal("expected dropped messages")
	}
	var all string
	for _, m := range prepared {
		all += m.Content
	}
	if !strings.Contains(all, "Incomplete verbatim excerpts") || !strings.Contains(all, "public API stable") || !strings.Contains(all, "Tests passed") {
		t.Fatalf("missing retained evidence: %s", all)
	}
	if stats.EstimatedInputTokens > stats.InputTokenBudget {
		t.Fatalf("budget exceeded: %+v", stats)
	}
}

func TestPrepareContextRetainsAttributedToolEvidence(t *testing.T) {
	calls := []provider.ToolCall{
		{ID: "edit", Function: provider.FunctionCall{Name: "edit_file", Arguments: `{"path":"app.go","old":"a","new":"b"}`}},
		{ID: "test", Function: provider.FunctionCall{Name: "run_command", Arguments: `{"command":"go test ./..."}`}},
	}
	messages := []provider.Message{
		{Role: "system", Content: "Instructions"},
		{Role: "user", Content: "Keep the API compatible."},
		{Role: "assistant", ToolCalls: calls},
		{Role: "tool", ToolCallID: "edit", Content: "Edited app.go"},
		{Role: "tool", ToolCallID: "test", Content: "PASS"},
		{Role: "user", Content: strings.Repeat("old ", 3000)},
		{Role: "assistant", Content: "investigation"},
		{Role: "user", Content: "Continue."},
	}
	prepared, stats, err := prepareContext(messages, nil, contextbudget.Limits{MaxWindow: 8192})
	if err != nil || stats.DroppedMessages == 0 {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	var text string
	for _, message := range prepared {
		text += message.Content
	}
	for _, want := range []string{"Keep the API compatible", "app.go", "go test", "PASS", "Tool calls are requests"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if stats.EstimatedInputTokens > stats.InputTokenBudget {
		t.Fatalf("budget exceeded: %+v", stats)
	}
}
