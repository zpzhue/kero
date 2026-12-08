package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"kero/internal/session"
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
	m.Update(confirmRequestMsg{prompt: "Run command?", reply: reply})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if <-reply || m.confirm != nil {
		t.Fatal("default Enter must deny and close the confirmation")
	}

	m.Update(confirmRequestMsg{prompt: "Run command?", reply: reply})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if !strings.Contains(ansi.Strip(m.View()), "› Allow once") {
		t.Fatal("Up did not select Allow once")
	}
	select {
	case <-reply:
		t.Fatal("moving the focus must not approve")
	default:
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !<-reply {
		t.Fatal("Enter did not confirm the explicitly selected action")
	}

	m.Update(confirmRequestMsg{prompt: "Run command?", reply: reply})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if <-reply {
		t.Fatal("approval must not be sticky")
	}
}

func TestApprovalPanelPreventsBlindApprovalInSmallTerminal(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 16, 5
	reply := make(chan bool, 1)
	m.Update(confirmRequestMsg{prompt: "Run command?", reply: reply})
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	select {
	case <-reply:
		t.Fatal("small window cannot safely approve")
	default:
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if <-reply {
		t.Fatal("escape must deny")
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

func TestPickerSearchAndEmptySelection(t *testing.T) {
	m := testModel(t)
	items := []session.Summary{{ID: "one", Title: "Alpha"}, {ID: "two", Title: "Beta", Preview: "needle"}}
	m.picker = &sessionPicker{items: items, all: items}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("needle")})
	if len(m.picker.items) != 1 || m.picker.items[0].ID != "two" {
		t.Fatalf("filtered: %+v", m.picker.items)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.picker == nil || len(m.picker.items) != 0 {
		t.Fatal("empty search must remain open")
	}
}

func TestCtrlDExitRequiresTwoPressesAndQuietConfirmation(t *testing.T) {
	m := testModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if m.exitPhase != exitArmed || !strings.Contains(m.View(), "Press Ctrl+D again") {
		t.Fatal("first press did not show the exit notice")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if m.exitPhase != exitConfirming {
		t.Fatal("second press did not schedule confirmation")
	}
	_, cmd := m.Update(exitTimerMsg{generation: m.exitGeneration, phase: exitConfirming})
	if cmd == nil {
		t.Fatal("confirmed exit did not quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("confirmed exit returned a non-quit command")
	}
}

func TestCtrlDResetsOnInputTimeoutAndRepeatedEvents(t *testing.T) {
	m := testModel(t)
	base := time.Now()
	m.exitKey(base)
	first := exitTimerMsg{generation: m.exitGeneration, phase: exitArmed}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.exitPhase != exitIdle {
		t.Fatal("other input did not reset")
	}
	if _, cmd := m.Update(first); cmd != nil {
		t.Fatal("stale timer quit")
	}
	m.exitKey(base)
	m.exitKey(base.Add(exitWindow))
	if m.exitPhase != exitArmed {
		t.Fatal("press at expiry should start over")
	}
	m.resetExit()
	m.exitKey(base)
	m.exitKey(base.Add(exitWindow - time.Nanosecond))
	if m.exitPhase != exitConfirming {
		t.Fatal("press before expiry should confirm")
	}
	stale := exitTimerMsg{generation: m.exitGeneration, phase: exitConfirming}
	m.exitKey(base.Add(exitWindow))
	if m.exitPhase != exitRepeating {
		t.Fatal("repeated input did not cancel confirmation")
	}
	if _, cmd := m.Update(stale); cmd != nil {
		t.Fatal("repeated input allowed a stale quit")
	}
	m.Update(exitTimerMsg{generation: m.exitGeneration, phase: exitRepeating})
	if m.exitPhase != exitIdle {
		t.Fatal("repeat guard did not expire")
	}
}

func TestCtrlDDoesNotDiscardActiveState(t *testing.T) {
	for _, scenario := range []string{"draft", "busy", "queue", "approval", "picker"} {
		t.Run(scenario, func(t *testing.T) {
			m := testModel(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reply := make(chan bool, 1)
			switch scenario {
			case "draft":
				m.input.SetValue("  ")
			case "busy":
				m.busy = true
				m.cancel = cancel
			case "queue":
				m.queued = []string{"queued"}
			case "approval":
				m.confirm = &confirmRequest{prompt: "approve?", reply: reply}
			case "picker":
				m.picker = &sessionPicker{items: []session.Summary{{ID: "one"}}}
			}
			m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
			m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
			if m.exitPhase != exitIdle || m.exitNotice == "" {
				t.Fatal("active state allowed exit or omitted notice")
			}
			if _, cmd := m.Update(exitTimerMsg{generation: m.exitGeneration, phase: exitIdle}); cmd != nil {
				t.Fatal("blocked exit quit")
			}
			if scenario == "draft" && m.input.Value() != "  " {
				t.Fatal("draft changed")
			}
			if scenario == "busy" && ctx.Err() != nil {
				t.Fatal("task cancelled")
			}
			if scenario == "queue" && len(m.queued) != 1 {
				t.Fatal("queue changed")
			}
			if scenario == "approval" {
				select {
				case <-reply:
					t.Fatal("approval was answered")
				default:
				}
			}
			if scenario == "picker" && m.picker == nil {
				t.Fatal("picker closed")
			}
		})
	}
	m := testModel(t)
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd != nil {
		t.Fatal("idle Ctrl+C must not exit")
	}
	m.input.SetValue(" ")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if m.input.Value() != "" {
		t.Fatal("Ctrl+C did not clear whitespace draft")
	}
}

func TestStartupPickerCenteredSearchAndSmallScreen(t *testing.T) {
	items := make([]session.Summary, 12)
	for i := range items {
		items[i] = session.Summary{ID: fmt.Sprintf("id%d", i), Title: fmt.Sprintf("项目%d", i)}
	}
	p := newStartupPicker(items)
	p.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	view := ansi.Strip(p.View())
	lines := strings.Split(view, "\n")
	if len(lines) != 24 || !strings.Contains(view, "项目0") || !strings.Contains(view, "Esc cancel") {
		t.Fatalf("startup picker: %s", view)
	}
	if strings.Index(view, "╭") <= 80 {
		t.Fatal("picker was not vertically centered")
	}
	p.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("项目11")})
	if !strings.Contains(ansi.Strip(p.View()), "项目11") {
		t.Fatal("Unicode search did not match")
	}
	_, cmd := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || p.selected != "id11" {
		t.Fatalf("selected %q", p.selected)
	}
	p = newStartupPicker(items)
	p.Update(tea.WindowSizeMsg{Width: 32, Height: 7})
	for range 11 {
		p.View()
		p.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	view = ansi.Strip(p.View())
	if !strings.Contains(view, "项目11") || !strings.Contains(view, "Esc cancel") {
		t.Fatalf("small picker: %s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if lipgloss.Width(line) > 32 {
			t.Fatalf("line exceeds width: %q", line)
		}
	}
	_, cmd = p.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil || p.selected != "" {
		t.Fatal("cancel did not close without selection")
	}
}

func TestSessionPickerCentersWithoutCoveringDraft(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 80, 24
	m.input.SetValue("draft text")
	items := []session.Summary{{ID: "one", Title: "中文会话"}}
	m.picker = &sessionPicker{items: items, all: items}
	view := ansi.Strip(m.View())
	if lipgloss.Height(view) != m.height || !strings.Contains(view, "中文会话") || !strings.Contains(view, "draft text") || !strings.Contains(view, "Esc cancel") {
		t.Fatalf("picker view: %s", view)
	}
	if strings.Index(view, "╭") <= 80 {
		t.Fatal("session picker was not centered")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.picker != nil || m.input.Value() != "draft text" {
		t.Fatal("cancelling picker changed the draft")
	}
}

func TestWrappedCancellationIsNotAnErrorBanner(t *testing.T) {
	if !errorsIsCanceled(errors.Join(errors.New("request failed"), context.Canceled)) {
		t.Fatal("wrapped cancellation was reported as a provider failure")
	}
	if errorsIsCanceled(context.DeadlineExceeded) {
		t.Fatal("timeout was misreported as user cancellation")
	}
}
