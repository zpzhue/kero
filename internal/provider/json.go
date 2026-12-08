package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// readJSONReply does not emit text or release tool requests until the response
// is fully validated. A profile opts into JSON mode before a request is sent;
// Kero never retries a failed streaming turn implicitly.
func readJSONReply(ctx context.Context, body io.Reader, onText func(string)) (Message, error) {
	const maxBody = 16 << 20
	data, err := io.ReadAll(io.LimitReader(body, maxBody+1))
	if err != nil {
		return Message{}, fmt.Errorf("read JSON chat reply: %w", err)
	}
	if len(data) > maxBody {
		return Message{}, errors.New("JSON chat reply exceeded size limit")
	}
	var response struct {
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			Index   int     `json:"index"`
			Finish  string  `json:"finish_reason"`
			Message Message `json:"message"`
		} `json:"choices"`
	}
	if err = json.Unmarshal(data, &response); err != nil {
		return Message{}, fmt.Errorf("decode JSON chat reply: %w", err)
	}
	if len(response.Error) != 0 && string(response.Error) != "null" {
		return Message{}, errors.New("JSON chat endpoint returned an error")
	}
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	for _, choice := range response.Choices {
		if choice.Index != 0 {
			continue
		}
		m := choice.Message
		if m.Role != "assistant" || (m.Content == "" && len(m.ToolCalls) == 0) {
			return Message{}, errors.New("invalid JSON assistant reply")
		}
		if choice.Finish == "length" || choice.Finish == "content_filter" {
			return Message{}, fmt.Errorf("JSON chat reply stopped: %s", choice.Finish)
		}
		if len(m.ToolCalls) > 0 && choice.Finish != "tool_calls" && choice.Finish != "stop" && choice.Finish != "" {
			return Message{}, errors.New("unsupported JSON tool reply finish status")
		}
		if err := validateCalls(m.ToolCalls, "JSON chat reply"); err != nil {
			return Message{}, err
		}
		if onText != nil && m.Content != "" {
			onText(m.Content)
		}
		return m, nil
	}
	return Message{}, errors.New("JSON chat reply did not include a primary choice")
}

func validateCalls(calls []ToolCall, source string) error {
	seen := map[string]bool{}
	for _, call := range calls {
		if strings.TrimSpace(call.ID) == "" {
			return fmt.Errorf("%s ended with an incomplete tool call: missing call ID", source)
		}
		if seen[call.ID] {
			return fmt.Errorf("%s contained duplicate tool call IDs", source)
		}
		seen[call.ID] = true
		if call.Type != "" && call.Type != "function" {
			return fmt.Errorf("%s contained an unsupported tool call type", source)
		}
		if strings.TrimSpace(call.Function.Name) == "" {
			return fmt.Errorf("%s ended with an incomplete tool call: missing function name", source)
		}
		raw := call.Function.Arguments
		args := strings.Trim(raw, " \t\r\n")
		if args == "" || args[0] != '{' || !json.Valid([]byte(raw)) {
			return fmt.Errorf("%s ended with an incomplete tool call %q: arguments must be a JSON object", source, call.Function.Name)
		}
	}
	return nil
}
