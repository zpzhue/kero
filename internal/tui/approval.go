package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/terminal"
	"kero/internal/tools"
)

type approvalChoice int

const (
	approvalDeny approvalChoice = iota
	approvalSession
	approvalOnce
)

func (m *Model) approvalFits() bool {
	return m.width >= 28 && m.height >= 12
}

func (m *Model) approvalChoices() []approvalChoice {
	if m.confirm.scope.Operation == "" {
		return []approvalChoice{approvalOnce, approvalDeny}
	}
	return []approvalChoice{approvalOnce, approvalSession, approvalDeny}
}

func (m *Model) moveApproval(delta int, wrap bool) {
	options := m.approvalChoices()
	for i, option := range options {
		if m.confirm.choice == option {
			j := i + delta
			if wrap {
				j = (j + len(options)) % len(options)
			}
			m.confirm.choice = options[min(max(0, j), len(options)-1)]
			return
		}
	}
}

func (m *Model) selectApproval() {
	if !m.approvalFits() {
		return
	}
	choice := m.confirm.choice
	if choice == approvalSession && m.confirm.scope.Operation != "" {
		if m.approvalGrants == nil {
			m.approvalGrants = make(map[tools.ApprovalScope]struct{})
		}
		m.approvalGrants[m.confirm.scope] = struct{}{}
	}
	m.answerConfirm(choice != approvalDeny)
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
		m.selectApproval()
	case "up":
		m.moveApproval(-1, false)
	case "down":
		m.moveApproval(1, false)
	case "tab":
		m.moveApproval(1, true)
	case "shift+tab":
		m.moveApproval(-1, true)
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

func (m *Model) approvalPage() int { return max(1, min(12, m.height/2-4, m.height-10)) }

func (m *Model) approvalDetails() ([]string, int) {
	width := max(1, m.width-4)
	return strings.Split(ansi.Hardwrap(terminal.Safe(m.confirm.prompt), width, true), "\n"), width
}

func (m *Model) scrollApproval(delta int) {
	lines, _ := m.approvalDetails()
	m.confirm.offset = min(max(0, m.confirm.offset+delta), max(0, len(lines)-m.approvalPage()))
}

func (m *Model) confirmView() string {
	if !m.approvalFits() {
		if m.height < 2 {
			return ""
		}
		return ansi.Truncate("Resize · Esc denies", m.width, "…")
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
	body = append(body, dimStyle.Render(hint))
	labels := map[approvalChoice]string{approvalOnce: "Allow once", approvalSession: "Allow for this session", approvalDeny: "Deny"}
	for _, choice := range m.approvalChoices() {
		body = append(body, row(m.confirm.choice == choice, labels[choice]))
	}
	body = append(body, dimStyle.Render("↑/↓ · Enter · Esc"))
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("214")).
		Padding(0, 1).
		Width(width).
		Render(strings.Join(body, "\n"))
}
