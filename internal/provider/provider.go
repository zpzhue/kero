package provider

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Tool struct {
	Type     string         `json:"type"`
	Function ToolDefinition `json:"function"`
}

type ToolDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type Client struct {
	BaseURL      string
	APIKey       string
	Model        string
	HTTPClient   *http.Client
	NonStreaming bool
	// SessionID is an opaque conversation identifier, sent only to OpenCode Go.
	SessionID string
}

// StatusError records an HTTP rejection separately from stream failures.
type StatusError struct {
	Code       int
	RetryAfter time.Duration
}

var ErrIncompleteStream = errors.New("chat stream ended before completion")

func retryAfter(value string) time.Duration {
	if value == "" {
		return 0
	}
	if n, err := strconv.Atoi(value); err == nil && n >= 0 {
		if n > 60 {
			return time.Minute
		}
		return time.Duration(n) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

func (e *StatusError) Error() string {
	prefix := fmt.Sprintf("model endpoint returned HTTP %d", e.Code)
	switch e.Code {
	case http.StatusBadRequest:
		return prefix + ": check model settings and request compatibility"
	case http.StatusUnauthorized, http.StatusForbidden:
		return prefix + ": check API key and model access"
	case http.StatusNotFound:
		return prefix + ": check base URL and model ID"
	case http.StatusTooManyRequests:
		return prefix + ": rate limited"
	default:
		return prefix
	}
}

func isOpenCodeGo(u *url.URL) bool {
	if u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "opencode.ai") || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	// Match only the official Go chat routes, not Console or a custom proxy.
	switch u.EscapedPath() {
	case "/inference/go/openai/v1/chat/completions", "/inference/go/v1/chat/completions", "/zen/go/v1/chat/completions":
		return true
	default:
		return false
	}
}

// Chat streams an assistant response and calls onText for each text fragment.
func (c *Client) Chat(ctx context.Context, messages []Message, tools []Tool, onText func(string)) (Message, error) {
	var result Message
	body, err := json.Marshal(struct {
		Model    string    `json:"model"`
		Messages []Message `json:"messages"`
		Tools    []Tool    `json:"tools,omitempty"`
		Stream   bool      `json:"stream"`
	}{c.Model, messages, tools, !c.NonStreaming})
	if err != nil {
		return result, fmt.Errorf("encode chat request: %w", err)
	}
	endpoint := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return result, fmt.Errorf("create chat request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Kero")
	isGo := isOpenCodeGo(req.URL)
	if isGo {
		id := c.SessionID
		if id == "" {
			id = rand.Text()
		}
		req.Header.Set("x-opencode-session", id)
	}
	if c.NonStreaming {
		req.Header.Set("Accept", "application/json")
	} else {
		req.Header.Set("Accept", "text/event-stream")
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	if isGo {
		// Never forward a Go conversation identifier (or credentials) via redirects.
		restricted := *httpClient
		restricted.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		httpClient = &restricted
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return result, fmt.Errorf("chat request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Status and local advice are enough; never echo an arbitrary error body.
		return result, &StatusError{Code: resp.StatusCode, RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	}

	if c.NonStreaming {
		return readJSONReply(ctx, resp.Body, onText)
	}

	result.Role = "assistant"
	calls := make(map[int]*ToolCall)
	var content strings.Builder
	finished := false
	done := false
	var eventType string
	var dataLines []string
	process := func() error {
		if len(dataLines) == 0 {
			eventType = ""
			return nil
		}
		data := strings.Join(dataLines, "\n")
		dataLines = nil
		kind := eventType
		eventType = ""
		if data == "[DONE]" {
			done = true
			return nil
		}
		if kind == "error" {
			return errors.New("chat stream error returned by the provider")
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Index        int     `json:"index"`
				FinishReason *string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int          `json:"index"`
						ID       string       `json:"id"`
						Type     string       `json:"type"`
						Function FunctionCall `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return fmt.Errorf("decode chat stream: %w", err)
		}
		if len(chunk.Error) != 0 && string(chunk.Error) != "null" {
			return errors.New("chat stream error returned by the provider")
		}
		for _, choice := range chunk.Choices {
			if choice.Index != 0 {
				continue
			}
			if choice.Delta.Content != "" {
				content.WriteString(choice.Delta.Content)
				if onText != nil {
					onText(choice.Delta.Content)
				}
			}
			for _, fragment := range choice.Delta.ToolCalls {
				call := calls[fragment.Index]
				if call == nil {
					call = &ToolCall{}
					calls[fragment.Index] = call
				}
				// ID may be fragmented, or the gateway may repeat the entire ID.
				if fragment.ID != call.ID {
					call.ID += fragment.ID
				}
				// Type is categorical metadata, not a streamed string.
				if fragment.Type != "" {
					if fragment.Type != "function" {
						return errors.New("chat stream contained an unsupported tool call type")
					}
					call.Type = fragment.Type
				}
				call.Function.Name += fragment.Function.Name
				call.Function.Arguments += fragment.Function.Arguments
			}
			if choice.FinishReason != nil {
				finished = true
				// Surface an incomplete finish immediately: a later frame with
				// "stop" or an empty reason must not make this reply look
				// complete. Callers persist returned text as a whole reply.
				switch *choice.FinishReason {
				case "length":
					return errors.New("chat stream reached the output limit before the reply completed; partial text and tool calls were discarded")
				case "content_filter":
					return errors.New("chat stream was stopped by content filtering before the reply completed; partial text and tool calls were discarded")
				}
			}
		}
		return nil
	}

	scanner := bufio.NewScanner(resp.Body)
	// Tool arguments can contain large JSON strings; allow events up to 16 MiB.
	scanner.Buffer(make([]byte, 4096), 16<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := process(); err != nil {
				return Message{}, err
			}
			if done {
				break
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			value = ""
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "data":
			dataLines = append(dataLines, value)
		case "event":
			eventType = value
		}
	}
	if err := scanner.Err(); err != nil {
		return Message{}, fmt.Errorf("read chat stream: %w", err)
	}
	if !done && len(dataLines) != 0 {
		if err := process(); err != nil {
			return Message{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	if !done && !finished {
		return Message{}, ErrIncompleteStream
	}
	result.Content = content.String()
	indices := make([]int, 0, len(calls))
	for index := range calls {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		result.ToolCalls = append(result.ToolCalls, *calls[index])
	}
	if err := validateCalls(result.ToolCalls, "chat stream"); err != nil {
		return Message{}, err
	}
	return result, nil
}
