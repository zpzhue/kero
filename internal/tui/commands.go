package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/agent"
	"kero/internal/session"
	"kero/internal/terminal"
	"kero/internal/tools"
)

const helpText = "**Commands**\n\n" +
	"- /help — show this help\n" +
	"- /status — session, workspace, model, and permission status\n" +
	"- /models — list configured model profiles\n" +
	"- /model <name> — use a profile for this session\n" +
	"- /model auto — restore automatic or default selection\n" +
	"- /sessions — choose another session for this workspace\n" +
	"- /resume <id> — open a session by ID\n" +
	"- /exit — leave Kero\n\n" +
	"**Keys**\n\n" +
	"- Enter send; while a reply runs, Enter queues the message\n" +
	"- Alt+Enter or Ctrl+J insert a newline\n" +
	"- Type / for a command menu (↑/↓ select, Tab/Enter fill, Esc close)\n" +
	"- Tab complete a slash command\n" +
	"- Ctrl+O expand or collapse tool output\n" +
	"- Esc interrupt a reply, clear the input, or decline a prompt\n" +
	"- PgUp / PgDn scroll the conversation\n" +
	"- Ctrl+G enable or disable mouse scrolling (default off)\n" +
	"- Approval: ↑/↓ or PgUp/PgDn scroll, y approve, n/Esc deny\n" +
	"- Ctrl+C cancel a reply and its queue, clear the input, or exit\n"

func (m *Model) command(text string) tea.Cmd {
	switch {
	case text == "/exit" || text == "/quit":
		return tea.Quit
	case text == "/help":
		m.addSystem(helpText)
	case text == "/status":
		m.addSystem(m.statusText())
	case text == "/models":
		m.addSystem(m.modelsText())
	case text == "/model" || strings.HasPrefix(text, "/model "):
		m.selectModel(strings.TrimSpace(strings.TrimPrefix(text, "/model")))
	case strings.HasPrefix(text, "/model\t"):
		m.selectModel("")
	case text == "/sessions":
		m.openPicker()
	case strings.HasPrefix(text, "/resume "):
		id := strings.TrimSpace(strings.TrimPrefix(text, "/resume "))
		if id == "" {
			m.addSystem("Usage: /resume <session-id>")
			break
		}
		if id == m.sess.ID() {
			m.addSystem("Already in this session.")
			break
		}
		if err := m.switchSession(id); err != nil {
			m.addSystem("Cannot open session: " + err.Error())
		}
	default:
		m.addSystem("Unknown command. Type /help for available commands.")
	}
	return nil
}

func (m *Model) statusText() string {
	var b strings.Builder
	b.WriteString("**Status**\n\n")
	fmt.Fprintf(&b, "- Session: `%s`\n", terminal.Safe(m.sess.ID()))
	fmt.Fprintf(&b, "- Workspace: `%s`\n", terminal.Safe(m.root))
	fmt.Fprintf(&b, "- Permission: `%s`\n", terminal.Safe(m.permission))
	switch {
	case m.manualProfile != "":
		fmt.Fprintf(&b, "- Next selection: manual `%s`\n", terminal.Safe(m.manualProfile))
	case m.cfg.Routing.Enabled:
		b.WriteString("- Next selection: automatic routing\n")
	default:
		b.WriteString("- Next selection: default profile\n")
	}
	if m.lastRequest == "" {
		b.WriteString("- No model request since this session was opened\n")
	} else {
		fmt.Fprintf(&b, "- Last request: `%s`\n", terminal.Safe(m.lastRequest))
		fmt.Fprintf(&b, "- Reason: %s\n", terminal.Safe(m.lastReason))
	}
	return b.String()
}

func (m *Model) modelsText() string {
	var b strings.Builder
	b.WriteString("**Configured profiles**\n\n")
	current := m.manualProfile
	if current == "" {
		current = m.cfg.DefaultProfile
	}
	for _, name := range m.cfg.ProfileNames() {
		marker := ""
		if name == current {
			marker = "  (current)"
		}
		profile, err := m.cfg.SelectProfile(name)
		if err != nil {
			fmt.Fprintf(&b, "- `%s`%s\n", terminal.Safe(name), marker)
			continue
		}
		fmt.Fprintf(&b, "- `%s` — `%s`%s\n", terminal.Safe(name), terminal.Safe(profile.Model), marker)
	}
	return b.String()
}

func (m *Model) selectModel(name string) {
	if name == "" {
		m.addSystem("Usage: /model <name>, or /model auto")
		return
	}
	if name == "auto" {
		profile, err := m.cfg.SelectProfile("")
		if err != nil {
			m.addSystem("Cannot select the default model: " + err.Error())
			return
		}
		if _, err := agent.Client(profile); err != nil {
			m.addSystem("Cannot select the default model: " + err.Error())
			return
		}
		m.manualProfile = ""
		m.prefetchSelected()
		m.addSystem("Restored automatic or default model selection.")
		return
	}
	profile, err := m.cfg.SelectProfile(name)
	if err != nil {
		m.addSystem("Cannot select model: " + err.Error())
		return
	}
	_, err = agent.Client(profile)
	if err != nil {
		m.addSystem("Cannot select model: " + err.Error())
		return
	}
	m.manualProfile = name
	m.prefetchSelected()
	m.addSystem(fmt.Sprintf("Using profile `%s` (`%s`).", terminal.Safe(name), terminal.Safe(profile.Model)))
}

func (m *Model) openPicker() {
	sessions, err := session.List(m.root)
	if err != nil {
		m.addSystem("Cannot list sessions: " + err.Error())
		return
	}
	if len(sessions) == 0 {
		m.addSystem("No saved sessions for this workspace.")
		return
	}
	picker := &sessionPicker{items: sessions}
	for i, item := range sessions {
		if item.ID == m.sess.ID() {
			picker.cursor = i
			break
		}
	}
	m.picker = picker
	m.keepCursorVisible()
	m.layout()
}

func (m *Model) handlePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.picker.cursor > 0 {
			m.picker.cursor--
		}
		m.keepCursorVisible()
	case "down", "j":
		if m.picker.cursor < len(m.picker.items)-1 {
			m.picker.cursor++
		}
		m.keepCursorVisible()
	case "enter":
		id := m.picker.items[m.picker.cursor].ID
		m.picker = nil
		m.layout()
		if id == m.sess.ID() {
			return m, m.drainQueue()
		}
		if err := m.switchSession(id); err != nil {
			m.addSystem("Cannot open session: " + err.Error())
		}
		return m, m.drainQueue()
	case "esc", "ctrl+c":
		m.picker = nil
		m.layout()
		return m, m.drainQueue()
	}
	return m, nil
}

func (m *Model) keepCursorVisible() {
	const visible = 8
	if m.picker.cursor < m.picker.offset {
		m.picker.offset = m.picker.cursor
	}
	if m.picker.cursor >= m.picker.offset+visible {
		m.picker.offset = m.picker.cursor - visible + 1
	}
}

func (m *Model) switchSession(id string) error {
	next, messages, err := session.Open(id, m.root)
	if err != nil {
		return err
	}
	old := m.sess
	m.sess = next
	m.runner.Session = next
	m.runner.Workspace = new(tools.Workspace)
	m.runner.Messages = messages
	m.contextBytes = historySize(messages)
	if old != nil && old != next {
		_ = old.Close()
	}
	m.entries = historyEntries(messages)
	m.lastRequest, m.lastReason = "", ""
	m.invalidate()
	m.touch()
	m.follow = true
	m.addSystem(fmt.Sprintf("Opened session `%s`.", terminal.Safe(id)))
	return nil
}

func (m *Model) pickerView() string {
	width := max(24, m.width-6)
	const visible = 8
	end := min(len(m.picker.items), m.picker.offset+visible)
	var b strings.Builder
	b.WriteString(dimStyle.Render("Select a session  ·  ↑/↓ move  ·  Enter open  ·  Esc cancel"))
	b.WriteString("\n")
	for i := m.picker.offset; i < end; i++ {
		item := m.picker.items[i]
		cursor := "  "
		if i == m.picker.cursor {
			cursor = "› "
		}
		marker := ""
		if item.ID == m.sess.ID() {
			marker = "  [current]"
		}
		preview := terminal.Safe(item.Preview)
		if preview == "" {
			preview = "no user messages"
		}
		line := fmt.Sprintf("%s%s%s  %s  %s", cursor, item.Updated.Local().Format("2006-01-02 15:04"), marker, ansi.Truncate(preview, max(10, width-40), "…"), terminal.Safe(shortID(item.ID)))
		if i == m.picker.cursor {
			line = userStyle.Render(line)
		}
		b.WriteString(ansi.Truncate(line, width, "…"))
		b.WriteString("\n")
	}
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("62")).
		Padding(0, 1).
		Width(width)
	return box.Render(strings.TrimRight(b.String(), "\n"))
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
