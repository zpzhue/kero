package agent

import (
	"strings"
	"testing"

	"kero/internal/contextbudget"
	"kero/internal/provider"
)

func TestPrepareContextIncludesOmittedEvidenceWhenBudgetAllows(t *testing.T) {
	messages := []provider.Message{
		{Role:"system", Content:"Follow instructions."},
		{Role:"user", Content:"Keep the public API stable."},
		{Role:"assistant", Content:"Tests passed before the change."},
		{Role:"user", Content:strings.Repeat("old data ", 800)},
		{Role:"assistant", Content:"Old investigation."},
		{Role:"user", Content:"Continue."},
	}
	prepared, stats, err := prepareContext(messages, nil, contextbudget.Limits{MaxWindow:4096})
	if err != nil { t.Fatal(err) }
	if stats.DroppedMessages == 0 { t.Fatal("expected dropped messages") }
	var all string
	for _, m := range prepared { all += m.Content }
	if !strings.Contains(all, "Incomplete verbatim excerpts") || !strings.Contains(all, "public API stable") || !strings.Contains(all, "Tests passed") { t.Fatalf("missing retained evidence: %s", all) }
	if stats.EstimatedInputTokens > stats.InputTokenBudget { t.Fatalf("budget exceeded: %+v", stats) }
}
