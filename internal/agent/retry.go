package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"kero/internal/provider"
)

func retryableModelError(err error) (time.Duration, bool) {
	var status *provider.StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case 429, 502, 503, 504:
			return max(200*time.Millisecond, status.RetryAfter), status.RetryAfter <= 2*time.Second
		default:
			return 0, false
		}
	}
	if errors.Is(err, provider.ErrIncompleteStream) || errors.Is(err, io.ErrUnexpectedEOF) {
		return 200 * time.Millisecond, true
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return 200 * time.Millisecond, true
	}
	return 0, false
}

// Retry just the current request, once, before anything has appeared in the
// UI. Tools are not dispatched until the provider returns a complete reply.
func (r *Runner) chatTurn(ctx context.Context, c *provider.Client, messages []provider.Message, definitions []provider.Tool, emit func(Event)) (provider.Message, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return provider.Message{}, err
		}
		visible := false
		r.Metrics.ModelRequests++
		emit(Event{Kind: EventRequestStart})
		reply, err := c.Chat(ctx, messages, definitions, func(text string) {
			if text != "" {
				visible = true
			}
			emit(Event{Kind: EventDelta, Text: text})
		})
		delay, retry := retryableModelError(err)
		if err == nil || attempt != 0 || visible || !retry {
			return reply, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return provider.Message{}, ctx.Err()
		case <-timer.C:
		}
		r.Metrics.ModelRetries++
		emit(Event{Kind: EventNotice, Text: "Model request interrupted before a usable reply; retrying once. No tool action from that response ran."})
	}
}
