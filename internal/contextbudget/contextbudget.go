// Package contextbudget prepares bounded provider requests from conversation history.
package contextbudget

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"kero/internal/provider"
)

const (
	requestOverhead        = 8
	messageOverhead        = 8
	toolCallOverhead       = 8
	toolDefinitionOverhead = 8
	minToolResultBytes     = 256
	toolResultMarker       = "\n[... %d bytes omitted from this tool result to fit the context budget; the full result remains in the saved session log ...]\n"
)

// Limits specifies the total context window and the tokens reserved for output.
// MaxWindow must be positive and ReserveOutput must be in [0, MaxWindow).
type Limits struct {
	MaxWindow     int
	ReserveOutput int
}

// Stats describes the prepared request, including its system messages and tools.
type Stats struct {
	EstimatedInputTokens int
	InputTokenBudget     int
	DroppedMessages      int
	ShortenedToolResults int
}

// Prepare keeps system messages and the longest suffix of whole turns that fits.
// A user message starts a turn, which includes any following assistant messages,
// tool calls, and tool results up to the next user message. Conversation before
// the first user message is grouped together. The latest turn may be awaiting
// an assistant response, but all tool calls must have matching results.
//
// When the latest turn would not fit because of verbose tool results, their
// content is shortened to bounded head and tail excerpts with an explicit
// omission marker, keeping tool call IDs, group order, and all other messages.
// The original tool result error is returned when the turn cannot fit even
// after shortening.
//
// Estimates charge one token per UTF-8 byte, plus framing allowances. Prepare
// leaves history unchanged. The returned messages may share storage with the
// input and are intended for read-only use in a provider request.
func Prepare(messages []provider.Message, tools []provider.Tool, limits Limits) ([]provider.Message, Stats, error) {
	if limits.MaxWindow <= 0 || limits.ReserveOutput < 0 || limits.ReserveOutput >= limits.MaxWindow {
		return nil, Stats{}, fmt.Errorf("invalid context limits: maximum window %d, output reserve %d", limits.MaxWindow, limits.ReserveOutput)
	}

	stats := Stats{
		InputTokenBudget:     limits.MaxWindow - limits.ReserveOutput,
		EstimatedInputTokens: requestOverhead,
	}
	if len(tools) > 0 {
		encoded, err := json.Marshal(tools)
		if err != nil {
			return nil, Stats{}, fmt.Errorf("estimate tool definitions: %w", err)
		}
		stats.EstimatedInputTokens += len(encoded) + toolDefinitionOverhead
	}

	systemCount := 0
	for _, message := range messages {
		if message.Role == "system" {
			systemCount++
			stats.EstimatedInputTokens += estimateMessage(message)
		}
	}
	if stats.EstimatedInputTokens > stats.InputTokenBudget {
		return nil, Stats{}, fmt.Errorf("system messages and tool definitions require an estimated %d input tokens, exceeding the budget of %d", stats.EstimatedInputTokens, stats.InputTokenBudget)
	}
	if err := validateToolGroups(messages); err != nil {
		return nil, Stats{}, err
	}

	if shortened, count := shortenLatestTurnToolResults(messages, stats.InputTokenBudget-stats.EstimatedInputTokens); count > 0 {
		messages = shortened
		stats.ShortenedToolResults = count
	}

	firstKept := len(messages)
	keptSystems := 0
	for firstKept > 0 {
		start := firstKept
		turnTokens, turnSystems := 0, 0
		for start > 0 {
			start--
			message := messages[start]
			if message.Role == "system" {
				turnSystems++
				continue
			}
			turnTokens += estimateMessage(message)
			if message.Role == "user" {
				break
			}
		}
		if turnTokens > stats.InputTokenBudget-stats.EstimatedInputTokens {
			if firstKept == len(messages) {
				return nil, Stats{}, fmt.Errorf("latest turn requires an estimated %d input tokens with system messages and tool definitions, exceeding the budget of %d; send a short new message to continue without that turn, start a new session, or select a model with a larger context window; repeat any constraints and verification results needed because omitted history is not sent", turnTokens+stats.EstimatedInputTokens, stats.InputTokenBudget)
			}
			break
		}
		stats.EstimatedInputTokens += turnTokens
		keptSystems += turnSystems
		firstKept = start
	}

	prefixSystems := systemCount - keptSystems
	stats.DroppedMessages = firstKept - prefixSystems
	if stats.DroppedMessages == 0 {
		return messages, stats, nil
	}
	if prefixSystems == 0 {
		return messages[firstKept:], stats, nil
	}
	prepared := make([]provider.Message, 0, len(messages)-stats.DroppedMessages)
	for _, message := range messages[:firstKept] {
		if message.Role == "system" {
			prepared = append(prepared, message)
		}
	}
	return append(prepared, messages[firstKept:]...), stats, nil
}

// shortenLatestTurnToolResults returns a copy of messages with verbose tool
// results in the latest turn shortened just enough to fit limit estimated input
// tokens, which excludes the system messages and tool definitions already
// counted. Results whose marked excerpt would not be smaller are left
// unchanged, so the estimate always matches what is sent. It leaves the input
// and every tool call ID untouched, and returns no count when the turn already
// fits or cannot fit with the minimum retained evidence.
func shortenLatestTurnToolResults(messages []provider.Message, limit int) ([]provider.Message, int) {
	start := 0
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			start = i
			break
		}
	}
	turnTokens := 0
	var results []int
	maxLength := 0
	for i := start; i < len(messages); i++ {
		message := messages[i]
		if message.Role == "system" {
			continue
		}
		turnTokens += estimateMessage(message)
		if message.Role == "tool" && len(message.Content) > 0 {
			results = append(results, i)
			maxLength = max(maxLength, len(message.Content))
		}
	}
	if turnTokens <= limit || len(results) == 0 || maxLength <= minToolResultBytes {
		return nil, 0
	}
	tokensFor := func(retained int) int {
		total := 0
		for i := start; i < len(messages); i++ {
			message := messages[i]
			if message.Role == "system" {
				continue
			}
			if message.Role == "tool" && len(message.Content) > retained {
				total += messageOverhead + len(message.Role) + shortenedContentLength(message.Content, retained) + len(message.ToolCallID)
				continue
			}
			total += estimateMessage(message)
		}
		return total
	}
	if tokensFor(minToolResultBytes) > limit {
		return nil, 0
	}
	low, high := minToolResultBytes, maxLength-1
	best := minToolResultBytes - 1
	for low <= high {
		middle := low + (high-low)/2
		if tokensFor(middle) <= limit {
			best, low = middle, middle+1
		} else {
			high = middle - 1
		}
	}
	if best < minToolResultBytes {
		return nil, 0
	}
	prepared := make([]provider.Message, len(messages))
	copy(prepared, messages)
	shortened := 0
	for _, index := range results {
		content := messages[index].Content
		if len(content) <= best {
			continue
		}
		if truncated := shortenToolResult(content, best); truncated != content {
			prepared[index].Content = truncated
			shortened++
		}
	}
	if shortened == 0 {
		return nil, 0
	}
	return prepared, shortened
}

// retainedBounds splits content into head and tail rune-aligned bounds.
func retainedBounds(content string, retained int) (head, start int) {
	head, tail := retained/3, retained-retained/3
	for head > 0 && !utf8.RuneStart(content[head]) {
		head--
	}
	start = len(content) - tail
	if start < head {
		start = head
	}
	for start < len(content) && !utf8.RuneStart(content[start]) {
		start++
	}
	return head, start
}

func shortenToolResult(content string, retained int) string {
	head, start := retainedBounds(content, retained)
	marked := content[:head] + fmt.Sprintf(toolResultMarker, start-head) + content[start:]
	if len(marked) >= len(content) {
		return content
	}
	return marked
}

func shortenedContentLength(content string, retained int) int {
	head, start := retainedBounds(content, retained)
	marked := head + len(fmt.Sprintf(toolResultMarker, start-head)) + len(content) - start
	return min(marked, len(content))
}

func estimateMessage(message provider.Message) int {
	tokens := messageOverhead + len(message.Role) + len(message.Content) + len(message.ToolCallID)
	for _, call := range message.ToolCalls {
		tokens += toolCallOverhead + len(call.ID) + len(call.Type) + len(call.Function.Name) + len(call.Function.Arguments)
	}
	return tokens
}

func validateToolGroups(messages []provider.Message) error {
	pending := make(map[string]struct{})
	for i, message := range messages {
		if message.Role == "tool" {
			if message.ToolCallID == "" || len(message.ToolCalls) != 0 {
				return fmt.Errorf("invalid tool result at message %d", i+1)
			}
			if _, exists := pending[message.ToolCallID]; !exists {
				return fmt.Errorf("tool result at message %d has no pending call for ID %q", i+1, message.ToolCallID)
			}
			delete(pending, message.ToolCallID)
			continue
		}
		if len(pending) != 0 {
			return fmt.Errorf("%d tool call(s) still need results before message %d", len(pending), i+1)
		}
		if message.Role == "" || message.ToolCallID != "" || len(message.ToolCalls) != 0 && message.Role != "assistant" {
			return fmt.Errorf("invalid chat message at position %d", i+1)
		}
		for _, call := range message.ToolCalls {
			if call.ID == "" {
				return fmt.Errorf("tool call at message %d has no ID", i+1)
			}
			if _, exists := pending[call.ID]; exists {
				return fmt.Errorf("duplicate tool call ID %q at message %d", call.ID, i+1)
			}
			pending[call.ID] = struct{}{}
		}
	}
	if len(pending) != 0 {
		return fmt.Errorf("latest turn has %d tool call(s) without results", len(pending))
	}
	return nil
}
