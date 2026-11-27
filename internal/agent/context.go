package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"kero/internal/contextbudget"
	"kero/internal/provider"
)

// prepareContext retains bounded verbatim excerpts from omitted history when there
// is room. Excerpts are clearly marked as incomplete historical evidence.
func prepareContext(messages []provider.Message, definitions []provider.Tool, limits contextbudget.Limits) ([]provider.Message, contextbudget.Stats, error) {
	prepared, stats, err := contextbudget.Prepare(messages, definitions, limits)
	if err != nil || stats.DroppedMessages == 0 { return prepared, stats, err }
	reserve := min(4096, limits.MaxWindow/8)
	if reserve < 256 || limits.MaxWindow-reserve <= limits.ReserveOutput { return prepared, stats, nil }
	smaller := limits
	smaller.MaxWindow -= reserve
	kept, smallerStats, err := contextbudget.Prepare(messages, definitions, smaller)
	if err != nil { return prepared, stats, nil }
	var omitted []provider.Message
	remaining := smallerStats.DroppedMessages
	for _, msg := range messages {
		if remaining == 0 { break }
		if msg.Role != "system" { omitted = append(omitted, msg); remaining-- }
	}
	if remaining != 0 { return prepared, stats, nil }
	const header = "Incomplete verbatim excerpts from earlier omitted conversation, newest first. Do not assume omitted details or that old verification still applies:\n"
	var b strings.Builder
	b.WriteString(header)
	for i := len(omitted)-1; i >= 0; i-- {
		msg := omitted[i]
		text := msg.Content
		if len(msg.ToolCalls) > 0 {
			encoded, _ := json.Marshal(msg.ToolCalls)
			text += " " + string(encoded)
		}
		if text == "" { continue }
		runes := []rune(text)
		if len(runes) > 400 { text = string(runes[:400]) + " [excerpt truncated]" }
		encoded, _ := json.Marshal(text)
		line := fmt.Sprintf("%s: %s\n", msg.Role, encoded)
		if b.Len()+len(line)+64 > reserve { continue }
		b.WriteString(line)
	}
	if b.Len() == len(header) { return prepared, stats, nil }
	withMemory := make([]provider.Message, 0, len(kept)+1)
	inserted := false
	for _, msg := range kept {
		if !inserted && msg.Role != "system" {
			withMemory = append(withMemory, provider.Message{Role:"user", Content:b.String()})
			inserted = true
		}
		withMemory = append(withMemory, msg)
	}
	if !inserted { return prepared, stats, nil }
	smallerStats.EstimatedInputTokens += len(b.String()) + len("user") + 8
	smallerStats.InputTokenBudget = stats.InputTokenBudget
	return withMemory, smallerStats, nil
}
