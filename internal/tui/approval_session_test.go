package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
)

func TestApprovalPanelKeepsConversationAndDraft(t *testing.T) {
	m := testModel(t)
	m.addSystem("A prior reply stays visible.")
	m.input.SetValue("my unfinished draft")
	m.input.CursorEnd()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	reply := make(chan bool, 1)
	m.Update(confirmRequestMsg{
		prompt: "Run command in workspace:\ngo test ./...",
		scope:  tools.ApprovalScope{Operation: "run_command", Root: "workspace", Target: "go test ./..."},
		reply:  reply,
	})
	view := ansi.Strip(m.View())
	conversation := strings.Index(view, "A prior reply stays visible.")
	approval := strings.Index(view, "Approve command?")
	if conversation < 0 || approval <= conversation || strings.Contains(view, "my unfinished draft") || !strings.Contains(view, "Allow for this session") {
		t.Fatalf("expected history above approval replacing composer:\n%s", view)
	}
	if lipgloss.Height(view) != m.height || lipgloss.Width(view) > m.width {
		t.Fatalf("approval screen exceeds terminal dimensions: %dx%d", lipgloss.Width(view), lipgloss.Height(view))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if <-reply || !strings.Contains(ansi.Strip(m.View()), "my unfinished draft") {
		t.Fatal("Esc should deny and restore the composer draft")
	}
}

func TestSessionGrantIsExactAndClearedOnSwitch(t *testing.T) {
	m := testModel(t)
	m.root = t.TempDir()
	request := func(scope tools.ApprovalScope) chan bool {
		reply := make(chan bool, 1)
		m.Update(confirmRequestMsg{prompt: "Request details", scope: scope, reply: reply})
		return reply
	}
	scope := tools.ApprovalScope{Operation: "run_command", Root: "/workspace", Target: "go test ./..."}
	first := request(scope)
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	select {
	case <-first:
		t.Fatal("moving onto session approval must not approve")
	default:
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !<-first || m.confirm != nil {
		t.Fatal("explicit session approval should resolve the request")
	}
	repeated := request(scope)
	select {
	case ok := <-repeated:
		if !ok || m.confirm != nil {
			t.Fatal("same request should be approved silently")
		}
	default:
		t.Fatal("exact request asked again")
	}
	for _, changed := range []tools.ApprovalScope{
		{Operation: scope.Operation, Root: scope.Root, Target: scope.Target + " -v"},
		{Operation: scope.Operation, Root: "/different", Target: scope.Target},
		{Operation: "edit_file", Root: scope.Root, Target: scope.Target},
	} {
		reply := request(changed)
		if m.confirm == nil {
			t.Fatal("grant leaked to a different scope")
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if <-reply {
			t.Fatal("default choice must deny new requests")
		}
	}
	next, _, err := session.Open("", m.root)
	if err != nil {
		t.Fatal(err)
	}
	id := next.ID()
	if err := next.AppendMessage(provider.Message{Role: "user", Content: "another task"}); err != nil {
		_ = next.Close()
		t.Fatal(err)
	}
	_ = next.Close()
	if err := m.switchSession(id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.sess.Close() })
	request(scope)
	if m.confirm == nil {
		t.Fatal("grant leaked into a different session")
	}
}
