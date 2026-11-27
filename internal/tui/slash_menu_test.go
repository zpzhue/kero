package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func slashMenuType(m *Model, text string) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
}

func slashMenuView(m *Model) string {
	return ansi.Strip(m.View())
}

func TestSlashMenuAppearsAndFilters(t *testing.T) {
	m := testModel(t)
	slashMenuType(m, "/")
	view := slashMenuView(m)
	for _, command := range []string{"/model", "/status"} {
		if !strings.Contains(view, command) {
			t.Errorf("menu missing %q: %s", command, view)
		}
	}

	slashMenuType(m, "mod")
	view = slashMenuView(m)
	for _, command := range []string{"/model", "/models"} {
		if !strings.Contains(view, command) {
			t.Errorf("filtered menu missing %q: %s", command, view)
		}
	}
	if strings.Contains(view, "/status") {
		t.Errorf("filtered menu contains unrelated command: %s", view)
	}
}

func TestSlashMenuSelectionDoesNotExecute(t *testing.T) {
	for _, key := range []tea.KeyType{tea.KeyTab, tea.KeyEnter} {
		t.Run(tea.KeyMsg{Type: key}.String(), func(t *testing.T) {
			m := testModel(t)
			slashMenuType(m, "/stat")
			m.Update(tea.KeyMsg{Type: key})
			if got := m.input.Value(); got != "/status" {
				t.Fatalf("input = %q, want /status", got)
			}
			if len(m.entries) != 0 || m.busy || len(m.queued) != 0 {
				t.Fatalf("selection executed a command: entries=%d busy=%v queue=%v", len(m.entries), m.busy, m.queued)
			}
		})
	}
}

func TestSlashMenuArrowKeysMoveSelection(t *testing.T) {
	choose := func(keys ...tea.KeyType) string {
		m := testModel(t)
		slashMenuType(m, "/mod")
		for _, key := range keys {
			m.Update(tea.KeyMsg{Type: key})
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		return m.input.Value()
	}
	first := choose()
	next := choose(tea.KeyDown)
	back := choose(tea.KeyDown, tea.KeyUp)
	if !strings.HasPrefix(first, "/mod") || !strings.HasPrefix(next, "/mod") || first == next {
		t.Fatalf("down did not select a different matching command: first=%q next=%q", first, next)
	}
	if back != first {
		t.Fatalf("down then up selected %q, want %q", back, first)
	}
}

func TestSlashMenuEscapePreservesInput(t *testing.T) {
	m := testModel(t)
	slashMenuType(m, "/mod")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if got := m.input.Value(); got != "/mod" {
		t.Fatalf("input after escape = %q, want /mod", got)
	}
	if view := slashMenuView(m); strings.Contains(view, "/models") {
		t.Fatalf("menu still visible after escape: %s", view)
	}
}

func TestSlashMenuAbsentForOrdinaryAndUnmatchedInput(t *testing.T) {
	for _, input := range []string{"hello", "hello /mod", "/no-such-command"} {
		t.Run(input, func(t *testing.T) {
			m := testModel(t)
			slashMenuType(m, input)
			view := slashMenuView(m)
			if strings.Contains(view, "/status") || strings.Contains(view, "/models") {
				t.Fatalf("unexpected command menu for %q: %s", input, view)
			}
		})
	}
}

func TestSlashMenuKeepsInputVisibleInSmallWindow(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	slashMenuType(m, "/mod")
	view := slashMenuView(m)
	if !strings.Contains(view, "/mod") {
		t.Fatalf("input not visible in small window: %s", view)
	}
	if got := lipgloss.Height(view); got > 10 {
		t.Fatalf("view height = %d, exceeds window height 10: %s", got, view)
	}
	if got := lipgloss.Width(view); got > 40 {
		t.Fatalf("view width = %d, exceeds window width 40: %s", got, view)
	}
}

func TestSlashMenuWhileBusyPreservesQueueAndCancellation(t *testing.T) {
	m := testModel(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.busy = true
	m.cancel = cancel
	m.queued = []string{"already queued"}
	slashMenuType(m, "/stat")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.input.Value(); got != "/status" {
		t.Fatalf("selection while busy = %q, want /status", got)
	}
	if len(m.queued) != 1 || m.queued[0] != "already queued" || ctx.Err() != nil {
		t.Fatalf("selection changed queue or canceled turn: queue=%v context=%v", m.queued, ctx.Err())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if ctx.Err() == nil || len(m.queued) != 0 {
		t.Fatalf("ctrl+c did not cancel turn and clear queue: context=%v queue=%v", ctx.Err(), m.queued)
	}
}

func TestSlashMenuEscapeWhileBusyKeepsDraftAndQueue(t *testing.T) {
	m := testModel(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.busy = true
	m.cancel = cancel
	m.queued = []string{"already queued"}
	slashMenuType(m, "/stat")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if ctx.Err() != nil || m.input.Value() != "/stat" {
		t.Fatalf("menu escape changed turn or draft: context=%v input=%q", ctx.Err(), m.input.Value())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.queued) != 2 || m.queued[1] != "/stat" || m.input.Value() != "" {
		t.Fatalf("draft was not queued: queue=%v input=%q", m.queued, m.input.Value())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if ctx.Err() == nil {
		t.Fatal("escape did not cancel the busy turn after menu dismissal")
	}
}
