package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/terminal"
)

func (m *Model) approvalFits() bool {
	return m.width >= 24 && m.height >= 10
}

func (m *Model) handleApprovalKey(key tea.KeyMsg) {
	switch key.String() {
	case "n", "N", "esc", "ctrl+c":
		m.answerConfirm(false)
	case "y", "Y":
		if m.approvalFits() {
			m.answerConfirm(true)
		}
	case "enter":
		if m.approvalFits() {
			m.answerConfirm(m.confirm.allowSelected)
		}
	case "up":
		m.confirm.allowSelected = true
	case "down":
		m.confirm.allowSelected = false
	case "tab", "shift+tab":
		m.confirm.allowSelected = !m.confirm.allowSelected
	case "pageup", "pgup":
		m.scrollApproval(-m.approvalPage())
	case "pagedown", "pgdown":
		m.scrollApproval(m.approvalPage())
	case "home":
		m.confirm.offset = 0
	case "end":
		lines, _ := m.approvalDetails()
		m.confirm.offset = max(0, len(lines)-m.approvalPage())
	case "k":
		m.scrollApproval(-1)
	case "j":
		m.scrollApproval(1)
	}
}

func (m *Model) approvalPage() int { return max(1, min(14, m.height-8)) }

func (m *Model) approvalDetails() ([]string, int) {
	width := max(1, min(88, m.width-6))
	return strings.Split(ansi.Hardwrap(terminal.Safe(m.confirm.prompt), width, true), "\n"), width
}

func (m *Model) scrollApproval(delta int) {
	lines, _ := m.approvalDetails()
	m.confirm.offset = min(max(0, m.confirm.offset+delta), max(0, len(lines)-m.approvalPage()))
}

func (m *Model) confirmView() string {
	if !m.approvalFits() {
		return fitLines(lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
			ansi.Truncate("Resize · Esc denies", m.width, "…")), m.height)
	}
	lines, width := m.approvalDetails()
	page := m.approvalPage()
	offset := min(m.confirm.offset, max(0, len(lines)-page))
	end := min(len(lines), offset+page)
	title := "Approval required"
	switch {
	case strings.HasPrefix(m.confirm.prompt, "Run command"):
		title = "Approve command?"
	case strings.HasPrefix(m.confirm.prompt, "Apply edit"):
		title = "Approve file edit?"
	}
	row := func(selected bool, text string) string {
		if selected {
			return toolStyle.Render("› " + text)
		}
		return dimStyle.Render("  " + text)
	}
	hint := fmt.Sprintf("Details %d–%d/%d", offset+1, end, len(lines))
	if len(lines) > page && width >= 37 {
		hint += " · PgUp/PgDn"
	}
	var body []string
	body = append(body, toolStyle.Render(title))
	body = append(body, lines[offset:end]...)
	body = append(body, dimStyle.Render(hint), row(m.confirm.allowSelected, "Allow once"), row(!m.confirm.allowSelected, "Deny"),
		dimStyle.Render("↑/↓ · Enter · Esc"))
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("214")).
		Padding(0, 1).
		Width(width).
		Render(strings.Join(body, "\n"))
	return fitLines(lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box), m.height)
}
