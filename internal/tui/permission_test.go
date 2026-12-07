package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestPermissionSwitchUpdatesExecutorWithoutChangingConfig(t *testing.T) {
	m := testModel(t)
	m.cfg.Permission = "ask"
	m.command("/permission plan")
	if m.permission != "plan" || m.runner.Permission != "plan" || m.cfg.Permission != "ask" {
		t.Fatalf("bad mode: UI=%q executor=%q config=%q", m.permission, m.runner.Permission, m.cfg.Permission)
	}
	m.command("/permission auto")
	if m.runner.Permission != "plan" {
		t.Fatal("slash command enabled auto")
	}
	m.command("/permission ask")
	if m.runner.Permission != "ask" || !strings.Contains(m.statusText(), "Permission: `ask`") {
		t.Fatal("failed to resume approval mode")
	}
}

func TestPermissionSwitchDoesNotQueueOrUnlock(t *testing.T) {
	m := testModel(t)
	m.command("/permission plan")
	m.busy = true
	m.input.SetValue("/permission ask")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.runner.Permission != "plan" || len(m.queued) != 0 {
		t.Fatal("permission change executed or was queued while busy")
	}
	m.busy = false
	m.planLocked = true
	m.command("/permission ask")
	if m.runner.Permission != "plan" || !strings.Contains(m.statusText(), "locked by --plan") {
		t.Fatal("changed a locked plan session")
	}
}
