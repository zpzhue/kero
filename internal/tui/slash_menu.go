package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/terminal"
)

const slashMenuMaxRows = 9

// slashDescriptions holds the short help shown next to each candidate.
// Candidates come from terminal.Commands(); unknown ones show no description.
var slashDescriptions = map[string]string{
	"/exit":            "leave Kero",
	"/help":            "show commands and keys",
	"/model":           "use a profile for this session: /model <name>",
	"/model auto":      "restore automatic or default selection",
	"/models":          "list configured model profiles",
	"/rename":          "rename current session: /rename <title>",
	"/resume":          "open a session by ID: /resume <id>",
	"/permission":      "show or change this session’s permission",
	"/permission plan": "restrict this session to file inspection",
	"/permission ask":  "require approval for edits and commands",
	"/sessions":        "choose another session for this workspace",
	"/diff":            "show current Git changes without editing",
	"/task-diff":       "view this task’s recorded changes",
	"/undo-task":       "revert unchanged native replacements",
	"/task":            "show saved task progress",
	"/delegate-write":  "edit exact files in a separate worktree",
	"/continue":        "resume an unfinished task",
	"/status":          "session, workspace, model, and permission",
}

func tuiCommands() []string {
	return append(terminal.Commands(), "/permission", "/permission plan", "/permission ask")
}

// slashMenu is the state of the slash-command popup above the composer.
// The menu itself is derived from the input value; only the selection and
// the Esc dismissal are stored.
type slashMenu struct {
	value     string // input value the cursor/offset belong to
	dismissed string // input value for which Esc closed the menu
	cursor    int
	offset    int
}

// slashSync resets the selection when the draft changes and re-arms the menu
// once the draft differs from the one that was dismissed.
func (m *Model) slashSync() {
	v := m.input.Value()
	if v == m.slash.value {
		return
	}
	m.slash.value = v
	m.slash.cursor, m.slash.offset = 0, 0
	if m.slash.dismissed != v {
		m.slash.dismissed = ""
	}
}

// slashItems returns the commands matching the draft, or nil when the menu
// must be closed: dialogs, empty or non-command text, multi-line drafts,
// arguments with no matching candidate, or after Esc.
func (m *Model) slashItems() []string {
	v := m.input.Value()
	if m.confirm != nil || m.picker != nil || m.slash.dismissed == v {
		return nil
	}
	if !strings.HasPrefix(v, "/") || strings.Contains(v, "\n") {
		return nil
	}
	var items []string
	for _, command := range tuiCommands() {
		if strings.HasPrefix(command, v) {
			items = append(items, command)
		}
	}
	return items
}

// slashFill puts a command into the draft without executing it.
func (m *Model) slashFill(command string) {
	m.input.SetValue(command)
	m.input.CursorEnd()
	m.slash.value = command
	m.slash.dismissed = ""
	m.slash.cursor, m.slash.offset = 0, 0
	for i, item := range m.slashItems() {
		if item == command {
			m.slash.cursor = i
			break
		}
	}
	m.layout()
}

// handleSlashKey consumes menu keys and reports whether the key was handled.
// Up/Down move, Tab/Enter fill the selection, Esc closes. Enter on a draft
// that already equals the selection is not consumed, so it executes normally.
func (m *Model) handleSlashKey(msg tea.KeyMsg) bool {
	items := m.slashItems()
	if len(items) == 0 {
		return false
	}
	cur := min(max(m.slash.cursor, 0), len(items)-1)
	switch msg.String() {
	case "up":
		if cur > 0 {
			cur--
		}
		m.slash.cursor = cur
		return true
	case "down":
		if cur < len(items)-1 {
			cur++
		}
		m.slash.cursor = cur
		return true
	case "tab":
		m.slashFill(items[cur])
		return true
	case "enter":
		if items[cur] == m.input.Value() {
			return false
		}
		m.slashFill(items[cur])
		return true
	case "esc":
		m.slash.dismissed = m.input.Value()
		return true
	}
	return false
}

// slashMenuView renders the popup. avail is the number of terminal rows it may
// use; the menu shrinks (or disappears) rather than covering the composer.
func (m *Model) slashMenuView(avail int) string {
	items := m.slashItems()
	width := m.width - 6
	if len(items) == 0 || width < 12 {
		return ""
	}
	rows := min(slashMenuMaxRows, len(items), avail-3) // 2 border rows + 1 hint row
	if rows < 1 {
		return ""
	}
	cur := min(max(m.slash.cursor, 0), len(items)-1)
	offset := m.slash.offset
	if cur < offset {
		offset = cur
	}
	if cur >= offset+rows {
		offset = cur - rows + 1
	}
	offset = max(0, min(offset, len(items)-rows))
	m.slash.offset = offset

	inner := width - 2
	col := 0
	for _, item := range items {
		col = max(col, lipgloss.Width(item))
	}
	lines := []string{ansi.Truncate(dimStyle.Render("↑/↓ select · Tab/Enter fill · Esc close"), inner, "…")}
	for i := offset; i < offset+rows; i++ {
		item := items[i]
		prefix := "  "
		if i == cur {
			prefix = "› "
		}
		head := prefix + item + strings.Repeat(" ", col-lipgloss.Width(item)+2)
		desc := ""
		if room := inner - lipgloss.Width(head); room > 3 {
			desc = ansi.Truncate(slashDescriptions[item], room, "…")
		}
		if i == cur {
			lines = append(lines, userStyle.Render(ansi.Truncate(head+desc, inner, "…")))
		} else {
			lines = append(lines, textStyle.Render(ansi.Truncate(head, inner, "…"))+dimStyle.Render(desc))
		}
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("62")).
		Padding(0, 1).
		Width(width).
		Render(strings.Join(lines, "\n"))
}
