package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/agent"
	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/terminal"
	"kero/internal/tools"
	"kero/internal/worktree"
)

const helpText = "**Commands**\n\n" +
	"- /help — show this help\n" +
	"- /diff — view staged, unstaged, and untracked Git changes\n" +
	"- /task-diff — view native replacements recorded for this task\n" +
	"- /undo-task — undo unchanged native replacements\n" +
	"- /task — show the saved task plan and observed results\n" +
	"- /delegate-write <new-worktree> <file[,file...]> -- <task> — isolated writing task, never merges\n" +
	"- /continue — resume an unfinished task without replaying commands\n" +
	"- /status — session, workspace, model, and permission status\n" +
	"- /permission plan|ask — set this session’s permission when idle\n" +
	"- /models — list configured model profiles\n" +
	"- /model <name> — use a profile for this session\n" +
	"- /model auto — restore automatic or default selection\n" +
	"- /sessions — choose another session for this workspace\n" +
	"- /rename <title> — rename the current session\n" +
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
	"- Ctrl+G enable or disable mouse scrolling (default on)\n" +
	"- Approval: ↑/↓ choose once/session/deny, Enter confirm, PgUp/PgDn view details; Esc denies\n" +
	"- Ctrl+C cancel a reply and its queue, or clear the input\n" +
	"- Ctrl+D twice within 2 seconds exit when idle with no draft\n"

func (m *Model) command(text string) tea.Cmd {
	switch {
	case text == "/exit" || text == "/quit":
		return tea.Quit
	case text == "/help":
		m.addSystem(helpText)
	case text == "/status":
		m.addSystem(m.statusText())
	case text == "/diff":
		root, id := m.root, m.sess.ID()
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			result, err := worktree.Diff(ctx, root)
			return diffResultMsg{sessionID: id, result: result, err: err}
		}
	case text == "/task-diff":
		t := m.sess.Task()
		if t.ChangesIncomplete {
			m.addSystem("Partial change record. Not safe to undo automatically.")
		}
		if len(t.Changes) == 0 {
			m.addSystem("No recorded existing-file replacements.")
		} else {
			m.addSystem(terminal.Safe(tools.DiffChanges(t.Changes)))
		}
	case text == "/undo-task":
		if m.busy || m.runner.Permission == "plan" {
			m.addSystem("Undo requires an idle session outside Plan mode.")
			return nil
		}
		ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
		n, err := agent.UndoTaskChanges(ctx, m.root, m.sess)
		stop()
		m.addSystem(fmt.Sprintf("Reverted %d recorded replacement(s).", n))
		if err != nil {
			m.addSystem(terminal.Safe(err.Error()))
		}
	case text == "/task":
		task := m.sess.Task()
		if task.ID == "" {
			m.addSystem("No saved task in this session.")
		} else {
			m.addSystem(terminal.Safe(agent.TaskSummary(task)))
		}
	case text == "/delegate-write" || strings.HasPrefix(text, "/delegate-write "):
		args, goal, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(text, "/delegate-write")), " -- ")
		fields := strings.Fields(args)
		if !ok || len(fields) != 2 || strings.TrimSpace(goal) == "" {
			m.addSystem("Usage: /delegate-write <new-worktree> <file[,file...]> -- <task>")
			return nil
		}
		if m.runner.Permission == "plan" {
			m.addSystem("Writing delegation is disabled in Plan mode.")
			return nil
		}
		return m.startTurnKind(text, false, &agent.WriteDelegation{Destination: fields[0], Files: strings.Split(fields[1], ","), Goal: goal})
	case text == "/continue":
		task := m.sess.Task()
		if task.ID == "" || task.Status == "finished" {
			m.addSystem("No unfinished task to continue.")
		} else {
			return m.startTurn("Continue the saved task", true)
		}
	case isPermissionCommand(text):
		m.selectPermission(strings.TrimSpace(strings.TrimPrefix(text, "/permission")))
	case text == "/models":
		m.addSystem(m.modelsText())
	case text == "/model" || strings.HasPrefix(text, "/model "):
		m.selectModel(strings.TrimSpace(strings.TrimPrefix(text, "/model")))
	case strings.HasPrefix(text, "/model\t"):
		m.selectModel("")
	case text == "/sessions":
		m.openPicker()
	case text == "/rename" || strings.HasPrefix(text, "/rename "):
		title := strings.TrimSpace(strings.TrimPrefix(text, "/rename"))
		if title == "" {
			m.addSystem("Usage: /rename <title>")
		} else if err := m.sess.AppendEvent("title", map[string]string{"title": title}); err != nil {
			m.addSystem("Cannot rename session: " + err.Error())
		} else {
			m.addSystem("Session title updated.")
		}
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
	if m.planLocked {
		if m.cfg.ProjectPlanOnly {
			b.WriteString("- Permission is locked by workspace plan_only\n")
		} else {
			b.WriteString("- Permission is locked by --plan for this invocation\n")
		}
	}
	switch {
	case m.manualProfile != "":
		fmt.Fprintf(&b, "- Next selection: manual `%s`\n", terminal.Safe(m.manualProfile))
	case m.cfg.ProjectProfile != "":
		fmt.Fprintf(&b, "- Next selection: workspace profile `%s`\n", terminal.Safe(m.cfg.ProjectProfile))
	case m.cfg.Routing.Enabled:
		b.WriteString("- Next selection: automatic routing\n")
	default:
		b.WriteString("- Next selection: default profile\n")
	}
	if !m.busy && m.runner.Metrics.ModelRequests > 0 {
		result := m.runner.Metrics
		fmt.Fprintf(&b, "- Last turn: %d model requests (%d retries), %d tool requests, %d identical reads repeated, %d edit failures (%s)\n",
			result.ModelRequests, result.ModelRetries, result.ToolRequests, result.RepeatedReadRequests, result.EditFailures, result.Elapsed.Round(time.Millisecond))
	}
	if m.lastRequest == "" {
		b.WriteString("- No model request since this session was opened\n")
	} else {
		fmt.Fprintf(&b, "- Last request: `%s`\n", terminal.Safe(m.lastRequest))
		fmt.Fprintf(&b, "- Reason: %s\n", terminal.Safe(m.lastReason))
	}
	return b.String()
}

func isPermissionCommand(text string) bool {
	return text == "/permission" || strings.HasPrefix(text, "/permission ") || strings.HasPrefix(text, "/permission\t")
}

func (m *Model) selectPermission(mode string) {
	if mode == "" {
		if m.planLocked {
			m.addSystem("Permission: plan (locked for this invocation).")
		} else {
			m.addSystem("Permission: " + terminal.Safe(m.permission) + ". Use /permission plan or /permission ask.")
		}
		return
	}
	if mode != "plan" && mode != "ask" {
		m.addSystem("Usage: /permission plan|ask")
		return
	}
	if m.busy || m.confirm != nil || len(m.queued) != 0 {
		m.addSystem("Wait for the current task and queued messages to finish, or cancel them, before changing permissions.")
		return
	}
	if m.planLocked && mode != "plan" {
		m.addSystem("Permission stays in Plan mode for this invocation.")
		return
	}
	m.permission, m.runner.Permission = mode, mode
	m.sessionPermissions[m.sess.ID()] = mode
	m.addSystem("Permission for this session: " + mode + ". Saved configuration is unchanged.")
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
	picker := &sessionPicker{items: sessions, all: sessions}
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
	id, done := m.pickerKey(msg)
	if !done {
		return m, nil
	}
	m.picker = nil
	m.layout()
	if id != "" && id != m.sess.ID() {
		if err := m.switchSession(id); err != nil {
			m.addSystem("Cannot open session: " + err.Error())
		}
	}
	return m, m.drainQueue()
}

// pickerKey handles navigation and filtering for both session pickers.
func (m *Model) pickerKey(msg tea.KeyMsg) (string, bool) {
	switch msg.String() {
	case "up":
		if m.picker.cursor > 0 {
			m.picker.cursor--
		}
		m.keepCursorVisible()
	case "down":
		if m.picker.cursor < len(m.picker.items)-1 {
			m.picker.cursor++
		}
		m.keepCursorVisible()
	case "enter":
		if len(m.picker.items) == 0 {
			return "", false
		}
		return m.picker.items[m.picker.cursor].ID, true
	case "esc", "ctrl+c":
		return "", true
	case "backspace":
		runes := []rune(m.picker.query)
		if len(runes) > 0 {
			m.picker.query = string(runes[:len(runes)-1])
			m.filterPicker()
		}
	default:
		if msg.Type == tea.KeyRunes {
			m.picker.query += string(msg.Runes)
			m.filterPicker()
		}
	}
	return "", false
}

type startupPicker struct {
	model    *Model
	selected string
}

func newStartupPicker(sessions []session.Summary) *startupPicker {
	return &startupPicker{model: &Model{width: 80, height: 24, picker: &sessionPicker{items: sessions, all: sessions}}}
}

func (p *startupPicker) Init() tea.Cmd { return nil }

func (p *startupPicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.model.width, p.model.height = msg.Width, msg.Height
	case tea.KeyMsg:
		id, done := p.model.pickerKey(msg)
		if done {
			p.selected = id
			return p, tea.Quit
		}
	}
	return p, nil
}

func (p *startupPicker) View() string { return p.model.pickerView(p.model.height) }

// SelectSession displays the same picker as /sessions without opening a session.
// A cancelled selection returns an empty ID.
func SelectSession(sessions []session.Summary) (string, error) {
	p := newStartupPicker(sessions)
	_, err := tea.NewProgram(p, tea.WithAltScreen()).Run()
	return p.selected, err
}

func (m *Model) filterPicker() {
	query := strings.ToLower(m.picker.query)
	m.picker.items = nil
	for _, item := range m.picker.all {
		if strings.Contains(strings.ToLower(item.Title+" "+item.Preview+" "+item.ID), query) {
			m.picker.items = append(m.picker.items, item)
		}
	}
	m.picker.cursor, m.picker.offset = 0, 0
}

func (m *Model) keepCursorVisible() {
	visible := max(1, m.pickerRows)
	if m.picker.cursor < m.picker.offset {
		m.picker.offset = m.picker.cursor
	}
	if m.picker.cursor >= m.picker.offset+visible {
		m.picker.offset = m.picker.cursor - visible + 1
	}
}

func (m *Model) recoveryText(messages []provider.Message) string {
	task, state := session.RecoverySummary(messages)
	model := m.sess.SavedModelSelection()
	if model == "" {
		model = "not recorded"
	}
	if task == "" {
		task = "not recorded"
	}
	return fmt.Sprintf("**Restored session**\n\n- Workspace: `%s`\n- Last saved model selection (not proof of a request): %s\n- Latest user task: %s\n- History: %s\n\nSaved history is shown here. The next model request may omit earlier turns due to its context budget; a notice identifies omissions.", terminal.Safe(m.root), terminal.Safe(model), terminal.Safe(task), state)
}

func (m *Model) switchSession(id string) error {
	next, messages, err := session.Open(id, m.root)
	if err != nil {
		return err
	}
	old := m.sess
	m.sess = next
	m.runner.Session = next
	mode := m.initialPermission
	if saved, ok := m.sessionPermissions[id]; ok && !m.planLocked {
		mode = saved
	}
	m.permission, m.runner.Permission = mode, mode
	m.runner.Workspace = new(tools.Workspace)
	m.approvalGrants = nil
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
	m.addSystem(m.recoveryText(messages))
	return nil
}

func (m *Model) pickerView(height int) string {
	if height <= 0 || m.width <= 0 {
		return ""
	}
	if height < 5 || m.width < 20 {
		label := "Esc cancel"
		if m.width < len(label) {
			label = "Esc"
		}
		return fitLines(lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, ansi.Truncate(label, m.width, "")), height)
	}
	width := min(96, m.width-6)
	m.pickerRows = min(8, height-4)
	m.keepCursorVisible()
	end := min(len(m.picker.items), m.picker.offset+m.pickerRows)
	var b strings.Builder
	header := "Search: " + strings.ReplaceAll(terminal.Safe(m.picker.query), "\n", " ")
	b.WriteString(dimStyle.Render(ansi.Truncate(header, width, "…")))
	b.WriteString("\n")
	help := "Up/Down move  Enter open  Esc cancel"
	if width < 38 {
		help = "Esc cancel"
	}
	b.WriteString(dimStyle.Render(ansi.Truncate(help, width, "")))
	b.WriteString("\n")
	for i := m.picker.offset; i < end; i++ {
		item := m.picker.items[i]
		cursor := "  "
		if i == m.picker.cursor {
			cursor = "› "
		}
		marker := ""
		if m.sess != nil && item.ID == m.sess.ID() {
			marker = " [current]"
		}
		title := terminal.Safe(item.Title)
		if title == "" {
			title = "Untitled"
		}
		preview := terminal.Safe(item.Preview)
		if preview == "" {
			preview = "no user messages"
		}
		line := fmt.Sprintf("%s%s%s  %s  %s — %s", cursor, item.Updated.Local().Format("2006-01-02 15:04"), marker, terminal.Safe(shortID(item.ID)), ansi.Truncate(title, 24, "…"), ansi.Truncate(preview, 35, "…"))
		if width < 55 {
			line = fmt.Sprintf("%s%s", cursor, title)
		}
		line = ansi.Truncate(line, width, "…")
		if i == m.picker.cursor {
			line = userStyle.Render(line)
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("62")).Padding(0, 1).Width(width).Render(strings.TrimRight(b.String(), "\n"))
	return fitLines(lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, box), height)
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
