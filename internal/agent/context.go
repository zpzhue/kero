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
	if err != nil || stats.DroppedMessages == 0 {
		return prepared, stats, err
	}
	reserve := min(4096, limits.MaxWindow/4)
	if reserve < 512 || limits.MaxWindow-reserve <= limits.ReserveOutput {
		return prepared, stats, nil
	}
	smaller := limits
	smaller.MaxWindow -= reserve
	kept, smallerStats, err := contextbudget.Prepare(messages, definitions, smaller)
	if err != nil || !sameLatestToolResults(prepared, kept) {
		return prepared, stats, nil
	}
	var omitted []provider.Message
	remaining := smallerStats.DroppedMessages
	for _, msg := range messages {
		if remaining == 0 {
			break
		}
		if msg.Role != "system" {
			omitted = append(omitted, msg)
			remaining--
		}
	}
	if remaining != 0 {
		return prepared, stats, nil
	}
	const header = "Incomplete verbatim excerpts from earlier omitted conversation, grouped by source (newest first within each group). Tool calls are requests, not proof of execution. Old results may no longer apply. Missing and truncated records are not evidence:\n"
	var groups [3][]string
	results := make(map[string]string)
	for _, msg := range omitted {
		if msg.Role == "tool" {
			results[msg.ToolCallID] = msg.Content
		}
	}
	excerpt := func(text string) string {
		runes := []rune(text)
		if len(runes) > 300 {
			return string(runes[:150]) + " [middle truncated] " + string(runes[len(runes)-150:])
		}
		return text
	}
	for i := len(omitted) - 1; i >= 0; i-- {
		msg := omitted[i]
		if msg.Role == "user" && msg.Content != "" {
			encoded, _ := json.Marshal(excerpt(msg.Content))
			groups[0] = append(groups[0], fmt.Sprintf("user message %d: %s\n", i+1, encoded))
		}
		for _, call := range msg.ToolCalls {
			if call.Function.Name != "edit_file" && call.Function.Name != "edit_file_batch" && call.Function.Name != "run_command" {
				continue
			}
			var args struct {
				Path    string `json:"path"`
				Command string `json:"command"`
			}
			if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
				args.Command = "[invalid tool arguments]"
			}
			result, found := results[call.ID]
			if !found {
				result = "[no result in omitted history]"
			}
			text := fmt.Sprintf("%s path: %s; command: %s; recorded result: %s", call.Function.Name, excerpt(args.Path), excerpt(args.Command), excerpt(result))
			encoded, _ := json.Marshal(excerpt(text))
			groups[1] = append(groups[1], fmt.Sprintf("tool request in message %d: %s\n", i+1, encoded))
		}
		if msg.Role == "assistant" && msg.Content != "" {
			encoded, _ := json.Marshal(excerpt(msg.Content))
			groups[2] = append(groups[2], fmt.Sprintf("assistant message %d: %s\n", i+1, encoded))
		}
	}
	var b strings.Builder
	b.WriteString(header)
	quota := (reserve - len(header) - 160) / len(groups)
	for group, lines := range groups {
		used, skipped := 0, 0
		for _, line := range lines {
			if used+len(line) > quota {
				skipped++
				continue
			}
			b.WriteString(line)
			used += len(line)
		}
		if skipped > 0 {
			fmt.Fprintf(&b, "group %d: %d additional records omitted for budget\n", group+1, skipped)
		}
	}
	if b.Len() == len(header) {
		return prepared, stats, nil
	}
	withMemory := make([]provider.Message, 0, len(kept)+1)
	inserted := false
	for _, msg := range kept {
		if !inserted && msg.Role != "system" {
			withMemory = append(withMemory, provider.Message{Role: "user", Content: b.String()})
			inserted = true
		}
		withMemory = append(withMemory, msg)
	}
	if !inserted {
		return prepared, stats, nil
	}
	smallerStats.EstimatedInputTokens += len(b.String()) + len("user") + 8
	smallerStats.InputTokenBudget = stats.InputTokenBudget
	return withMemory, smallerStats, nil
}

// sameLatestToolResults reports whether the excerpt pass preserved the latest
// turn's tool result contents chosen under the full request budget. A different
// representation means the smaller budget would have shortened otherwise-kept
// current output, so the optional historical excerpt is skipped instead.
func sameLatestToolResults(prepared, kept []provider.Message) bool {
	left, right := latestToolContents(prepared), latestToolContents(kept)
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func latestToolContents(messages []provider.Message) []string {
	start := 0
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			start = i
			break
		}
	}
	var contents []string
	for _, message := range messages[start:] {
		if message.Role == "tool" {
			contents = append(contents, message.Content)
		}
	}
	return contents
}
