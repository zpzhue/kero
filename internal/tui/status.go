package tui

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/modelinfo"
	"kero/internal/provider"
)

// historySize counts the UTF-8 bytes in stored conversation fields. It is not
// the model's token usage or the configured context window.
func historySize(messages []provider.Message) int {
	size := 0
	for _, message := range messages {
		size += len(message.Role) + len(message.Content) + len(message.ToolCallID)
		for _, call := range message.ToolCalls {
			size += len(call.ID) + len(call.Type) + len(call.Function.Name) + len(call.Function.Arguments)
		}
	}
	return size
}

// contextProgress estimates history against the selected model's window.
// Like the request budget, it conservatively treats each UTF-8 byte as a token.
func (m *Model) contextProgress() string {
	limits := m.turnLimits
	if !m.busy {
		limits = modelinfo.Limits{Window: modelinfo.DefaultWindow, Source: "default"}
		if profile, err := m.cfg.SelectProfile(m.manualProfile); err == nil {
			limits = m.profileLimits(profile)
		}
	}
	window := limits.Window
	if window <= 0 {
		window = modelinfo.DefaultWindow
	}
	percent := int(min(100, float64(m.contextBytes)*100/float64(window)))
	filled := percent / 10
	progress := "context ~[" + strings.Repeat("█", filled) + strings.Repeat("░", 10-filled) + "] " + compactTokens(m.contextBytes) + "/" + compactTokens(window)
	if limits.Source != "cache" {
		progress += " (" + limits.Source + ")"
	}
	return progress
}

func (m *Model) profileLimits(profile config.Profile) modelinfo.Limits {
	if target, ok := agent.Target(profile); ok {
		return m.resolver.Peek(target, profile.ContextTokens)
	}
	if profile.ContextTokens > 0 {
		return modelinfo.Limits{Window: profile.ContextTokens, Source: "config"}
	}
	return modelinfo.Limits{Window: modelinfo.DefaultWindow, Source: "default"}
}

func (m *Model) prefetchSelected() {
	profile, err := m.cfg.SelectProfile(m.manualProfile)
	if err != nil {
		return
	}
	if target, ok := agent.Target(profile); ok {
		m.resolver.Prefetch(target)
	}
}

func (m *Model) waitModelUpdate() tea.Cmd {
	updates, done := m.updates, m.done
	return func() tea.Msg {
		select {
		case <-updates:
			return modelUpdateMsg{}
		case <-done:
			return nil
		}
	}
}

func compactTokens(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	if n < 1000000 {
		return strconv.FormatFloat(float64(n)/1000, 'f', 1, 64) + "k"
	}
	return strconv.FormatFloat(float64(n)/1000000, 'f', 1, 64) + "M"
}

type gitStatus struct {
	available bool
	added     int
	deleted   int
}

type gitStatusMsg gitStatus
type gitStatusTickMsg struct{}

// readGitStatus runs outside the render loop. Each diff is relative to the
// index or HEAD respectively, so staged and unstaged changes are both counted.
func readGitStatus(root string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		status := gitStatus{}
		for _, args := range [][]string{
			{"diff", "--numstat", "-z", "--no-ext-diff", "--"},
			{"diff", "--cached", "--numstat", "-z", "--no-ext-diff", "--"},
		} {
			cmd := exec.CommandContext(ctx, "git", args...)
			cmd.Dir = root
			output, err := cmd.Output()
			if err != nil {
				return gitStatusMsg{}
			}
			for _, record := range strings.Split(string(output), "\x00") {
				fields := strings.SplitN(record, "\t", 3)
				if len(fields) != 3 {
					continue
				}
				added, errAdd := strconv.Atoi(fields[0])
				deleted, errDelete := strconv.Atoi(fields[1])
				if errAdd == nil && errDelete == nil {
					status.added += added
					status.deleted += deleted
				}
			}
		}
		status.available = true
		return gitStatusMsg(status)
	}
}
