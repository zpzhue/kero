package tui

import (
	"context"
	"testing"

	"github.com/charmbracelet/lipgloss"
	tea "github.com/charmbracelet/bubbletea"
)

func TestInputHeightTracksWrappedContent(t *testing.T) {
	m := testModel(t)
	m.width = 30
	for _, value := range []string{"", "a", " "} {
		m.input.SetValue(value)
		m.layout()
		if got := m.input.Height(); got != 1 {
			t.Fatalf("input %q height = %d, want 1", value, got)
		}
		if got := lipgloss.Height(m.inputView()); got != 3 {
			t.Fatalf("input %q rendered height = %d, want 3", value, got)
		}
	}
	m.input.SetValue("a very long line that exceeds the available input width")
	m.layout()
	if got := m.input.Height(); got <= 1 {
		t.Fatalf("wrapped input height = %d, want more than 1", got)
	}
}

func TestConfirmRequiresExplicitApproval(t *testing.T) {
	m := testModel(t)
	reply := make(chan bool, 1)
	m.confirm = &confirmRequest{prompt: "Run command?", reply: reply}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	select {
	case <-reply:
		t.Fatal("enter must not approve a pending command")
	default:
	}
	if m.confirm == nil {
		t.Fatal("enter dismissed the confirmation")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if !<-reply {
		t.Fatal("y did not approve the command")
	}
}

func TestEnterQueuesWhileBusy(t *testing.T) {
	m := testModel(t)
	m.busy = true
	m.input.SetValue("next task")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.queued) != 1 || m.queued[0] != "next task" {
		t.Fatalf("queued = %#v", m.queued)
	}
	if m.input.Value() != "" {
		t.Fatalf("input not cleared: %q", m.input.Value())
	}
}

func TestEscInterruptsBusyTurnAndKeepsDraft(t *testing.T) {
	m := testModel(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.busy = true
	m.cancel = cancel
	m.input.SetValue("draft")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if ctx.Err() == nil {
		t.Fatal("esc did not cancel the turn")
	}
	if m.input.Value() != "draft" {
		t.Fatalf("draft changed: %q", m.input.Value())
	}
}

func TestCtrlCStopsTurnAndClearsQueue(t *testing.T) {
	m := testModel(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.busy = true
	m.cancel = cancel
	m.queued = []string{"queued"}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if ctx.Err() == nil {
		t.Fatal("ctrl+c did not cancel the turn")
	}
	if len(m.queued) != 0 {
		t.Fatalf("queue not cleared: %#v", m.queued)
	}
}

func TestCtrlOTogglesToolDetail(t *testing.T) {
	m := testModel(t)
	m.entries = []entry{{kind: entryTool, text: "x", cacheKey: "cached", cacheWidth: m.width}}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	if !m.expandTools {
		t.Fatal("ctrl+o did not expand tools")
	}
	if m.entries[0].cacheKey != "" {
		t.Fatal("tool cache was not invalidated")
	}
}

func TestDrainQueueRunsCommandsWithoutStartingTurn(t *testing.T) {
	m := testModel(t)
	m.queued = []string{"/status"}
	if cmd := m.drainQueue(); cmd != nil {
		t.Fatal("status should not return a command")
	}
	if len(m.queued) != 0 || m.busy {
		t.Fatalf("queue=%#v busy=%v", m.queued, m.busy)
	}
	if len(m.entries) == 0 {
		t.Fatal("status output was not added")
	}
}
