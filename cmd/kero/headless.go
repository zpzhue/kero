package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/pflag"

	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/session"
	"kero/internal/tools"
)

type runEvent struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	Tool     string      `json:"tool,omitempty"`
	Session  string      `json:"session,omitempty"`
	Model    string      `json:"model,omitempty"`
	Schema   int         `json:"schema,omitempty"`
	Status   string      `json:"status,omitempty"`
	ExitCode *int        `json:"exit_code,omitempty"`
	Metrics  *runMetrics `json:"metrics,omitempty"`
}

type runMetrics struct {
	Requests  int   `json:"model_requests"`
	Retries   int   `json:"model_retries"`
	Tools     int   `json:"tool_requests"`
	ElapsedMS int64 `json:"elapsed_ms"`
}

func runHeadless(parent context.Context, args []string, root string, out io.Writer) error {
	flags := pflag.NewFlagSet("kero run", pflag.ContinueOnError)
	flags.SetOutput(out)
	format := flags.String("format", "text", "Output format: text, jsonl, or jsonl-v1")
	profile := flags.String("profile", "", "Configured model profile (default: use normal routing)")
	timeout := flags.Duration("timeout", 2*time.Minute, "Maximum time for the turn")
	flags.Usage = func() {
		fmt.Fprintln(out, "Usage: kero run [--format text|jsonl|jsonl-v1] [--profile name] [--timeout 2m] \"prompt\"")
		fmt.Fprintln(out, "Runs one read-only turn without asking for input.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || strings.TrimSpace(flags.Arg(0)) == "" {
		return errors.New("kero run requires one non-empty quoted prompt")
	}
	if *format != "text" && *format != "jsonl" && *format != "jsonl-v1" {
		return errors.New("output format must be text, jsonl, or jsonl-v1")
	}
	if *timeout <= 0 {
		return errors.New("timeout must be positive")
	}
	ctx, cancel := context.WithTimeout(parent, *timeout)
	defer cancel()
	c, err := config.LoadForWorkspace(root)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no saved configuration; run 'kero config' first")
	}
	if err != nil {
		return err
	}
	chosen, err := c.RouteProfile(flags.Arg(0), *profile)
	if err != nil {
		return err
	}
	client, err := agent.Client(chosen.Profile)
	if err != nil {
		return err
	}
	s, messages, err := session.Open("", root)
	if err != nil {
		return err
	}
	defer s.Close()
	enc := json.NewEncoder(out)
	var mu sync.Mutex
	var outputErr error
	event := func(e runEvent) {
		mu.Lock()
		defer mu.Unlock()
		if outputErr != nil {
			return
		}
		if *format != "text" {
			if *format == "jsonl-v1" {
				e.Schema = 1
			}
			outputErr = enc.Encode(e)
		} else {
			switch e.Type {
			case "text":
				_, outputErr = io.WriteString(out, e.Text)
			case "done":
				_, outputErr = io.WriteString(out, "\n")
			}
		}
		if outputErr != nil {
			cancel()
		}
	}
	event(runEvent{Type: "start", Session: s.ID(), Model: client.Model})
	runner := agent.Runner{
		Session: s, Workspace: new(tools.Workspace), Root: root,
		Permission: "plan", Client: client, Profile: chosen.Name,
		Window: chosen.Profile.ContextTokens, Messages: messages,
	}
	err = runner.Send(ctx, flags.Arg(0), func(e agent.Event) {
		switch e.Kind {
		case agent.EventDelta:
			event(runEvent{Type: "text", Text: e.Text})
		case agent.EventToolResult:
			result := runEvent{Type: "tool_result", Text: e.Text}
			if *format == "jsonl-v1" {
				result.Status = string(e.Outcome.State)
				if e.Outcome.HasExitCode {
					code := e.Outcome.ExitCode
					result.ExitCode = &code
				}
			}
			event(result)
		case agent.EventToolStart:
			event(runEvent{Type: "tool_start", Tool: e.Tool})
		case agent.EventNotice:
			event(runEvent{Type: "notice", Text: e.Text})
		}
	}, nil)
	if *format == "jsonl-v1" {
		status := "succeeded"
		detail := ""
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			status = "timed_out"
		case errors.Is(err, context.Canceled):
			status = "canceled"
		case err != nil:
			status = "failed"
		}
		if err != nil {
			detail = err.Error()
		}
		event(runEvent{Type: "result", Status: status, Text: detail, Metrics: &runMetrics{Requests: runner.Metrics.ModelRequests, Retries: runner.Metrics.ModelRetries, Tools: runner.Metrics.ToolRequests, ElapsedMS: runner.Metrics.Elapsed.Milliseconds()}})
	} else if err != nil {
		event(runEvent{Type: "error", Text: err.Error()})
	} else {
		event(runEvent{Type: "done"})
	}

	if outputErr != nil {
		return fmt.Errorf("write output: %w", outputErr)
	}
	return err
}
