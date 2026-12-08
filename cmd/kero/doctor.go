package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/provider"
)

const doctorEcho = "kero_doctor_echo"
const doctorValue = "kero-doctor"

func runDoctor(parent context.Context, args []string, out io.Writer) error {
	flags := pflag.NewFlagSet("kero doctor", pflag.ContinueOnError)
	flags.SetOutput(out)
	profileName := flags.String("profile", "", "Configured model profile (default: default profile)")
	timeout := flags.Duration("timeout", 30*time.Second, "Deadline for all checks")
	flags.Usage = func() {
		fmt.Fprintln(out, "Usage: kero doctor [--profile name] [--timeout 30s]")
		fmt.Fprintln(out, "Checks the model provider with synthetic data; never executes tool calls.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *timeout <= 0 {
		return errors.New("doctor accepts no prompt; timeout must be positive")
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	profile, err := cfg.SelectProfile(*profileName)
	if err != nil {
		return err
	}
	client, err := agent.Client(profile)
	if err != nil {
		return err
	}
	client.HTTPClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	fmt.Fprintf(out, "Model: %q\n", client.Model)
	ctx, cancel := context.WithTimeout(parent, *timeout)
	defer cancel()
	return checkDoctor(ctx, client, out)
}

func checkDoctor(ctx context.Context, c provider.Client, out io.Writer) error {
	if c.SessionID == "" {
		c.SessionID = rand.Text()
	}
	modelState, message := doctorModels(ctx, c)
	fmt.Fprintf(out, "%s  Model list: %s\n", modelState, message)

	mode := "Streaming"
	if c.NonStreaming {
		mode = "JSON response"
	}
	plain, err := c.Chat(ctx, []provider.Message{{Role: "user", Content: "Reply with the single word READY."}}, nil, nil)
	if err != nil {
		fmt.Fprintf(out, "FAIL  %s: %s\n", mode, doctorChatError(err))
		fmt.Fprintln(out, "SKIP  Tool call: text request did not succeed")
		return errors.New("provider self-check failed")
	}
	if strings.TrimSpace(plain.Content) == "" || len(plain.ToolCalls) != 0 {
		fmt.Fprintf(out, "FAIL  %s: expected a text reply without tool calls\n", mode)
		fmt.Fprintln(out, "SKIP  Tool call: text check did not succeed")
		return errors.New("provider self-check failed")
	}
	fmt.Fprintf(out, "OK    %s: received a complete text reply\n", mode)

	echo := provider.Tool{Type: "function", Function: provider.ToolDefinition{
		Name: doctorEcho, Description: "A synthetic probe. Return the supplied value unchanged.",
		Parameters: map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{"value": map[string]string{"type": "string"}},
			"required":   []string{"value"},
		},
	}}
	reply, err := c.Chat(ctx, []provider.Message{{
		Role: "user", Content: "Call kero_doctor_echo exactly once, with value kero-doctor. Do not answer in text.",
	}}, []provider.Tool{echo}, nil)
	if err != nil {
		fmt.Fprintf(out, "FAIL  Tool call: %s\n", doctorChatError(err))
		return errors.New("provider self-check failed")
	}
	if len(reply.ToolCalls) != 1 || !doctorMatches(reply.ToolCalls[0]) {
		fmt.Fprintln(out, "FAIL  Tool call: expected one valid synthetic echo call; received response was not executed")
		return errors.New("provider self-check failed")
	}
	fmt.Fprintln(out, "OK    Tool call: valid synthetic call received (not executed)")
	return nil
}

func doctorMatches(call provider.ToolCall) bool {
	if call.ID == "" || call.Type != "function" || call.Function.Name != doctorEcho {
		return false
	}
	var args map[string]string
	err := json.Unmarshal([]byte(call.Function.Arguments), &args)
	return err == nil && len(args) == 1 && args["value"] == doctorValue
}

func doctorModels(ctx context.Context, c provider.Client) (string, string) {
	endpoint, err := url.Parse(c.BaseURL)
	if err != nil || endpoint.Host == "" || endpoint.User != nil ||
		(endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return "WARN", "invalid HTTP(S) base URL"
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/models"
	endpoint.RawPath, endpoint.Fragment = "", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "WARN", "could not build model-list request"
	}
	req.Header.Set("Accept", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "WARN", "could not connect or model-list request timed out"
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "WARN", doctorStatus(resp.StatusCode)
	}
	const maxBody = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	var listing struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err != nil || len(body) > maxBody || json.Unmarshal(body, &listing) != nil || listing.Data == nil {
		return "WARN", "endpoint did not return a supported model listing"
	}
	for _, model := range listing.Data {
		if model.ID == c.Model {
			return "OK  ", "configured model ID is listed"
		}
	}
	return "WARN", "configured model ID was not listed; testing it directly"
}

func doctorChatError(err error) string {
	var httpErr *provider.StatusError
	if errors.As(err, &httpErr) {
		return doctorStatus(httpErr.Code)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "request timed out or was interrupted"
	}
	var networkErr *url.Error
	if errors.As(err, &networkErr) {
		return "could not connect to the configured endpoint; check the URL and server"
	}
	return "invalid or incomplete stream; check the model server and its streaming protocol"
}

func doctorStatus(code int) string {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("HTTP %d: check the key and model access", code)
	case http.StatusNotFound:
		return "HTTP 404: check the base URL, API path and model ID"
	case http.StatusTooManyRequests:
		return "HTTP 429: rate limited"
	default:
		return fmt.Sprintf("HTTP %d", code)
	}
}
