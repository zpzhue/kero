package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/agent"
	"kero/internal/provider"
	"kero/internal/terminal"
	"kero/internal/tools"
)

var (
	titleStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("62")).Padding(0, 1)
	textStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
	dimStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	userStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	assistantStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42"))
	toolStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	systemStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("244"))
	accentStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("62")).Bold(true)
	okStyle        = lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true)
	failStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	diffAddStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	diffDelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	diffHunkStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("45"))
)

func init() {
	chromastyles.Register(chroma.MustNewStyle("kero-readable", chroma.StyleEntries{
		chroma.Text: "#d0d0d0", chroma.Error: "#d0d0d0",
		chroma.Comment: "#888888", chroma.Keyword: "#80bfff",
		chroma.NameFunction: "#87d7af", chroma.LiteralString: "#d7af87",
		chroma.LiteralNumber: "#afafff", chroma.Operator: "#d0d0d0",
	}))
}

// toolFailed reports whether a tool result represents an error.
func toolFailed(result string) bool {
	return result == "Cancelled before execution" || result == "execution status unknown" ||
		strings.HasPrefix(result, "Error:") || strings.Contains(result, "\nError:")
}

// historyEntries converts restored messages into renderable entries.
func historyEntries(messages []provider.Message) []entry {
	calls := make(map[string]provider.ToolCall)
	var entries []entry
	for _, message := range messages {
		switch message.Role {
		case "user", "assistant":
			if message.Content != "" {
				kind := entryUser
				if message.Role == "assistant" {
					kind = entryAssistant
				}
				entries = append(entries, entry{kind: kind, text: message.Content})
			}
			for _, call := range message.ToolCalls {
				calls[call.ID] = call
			}
		case "tool":
			call := calls[message.ToolCallID]
			e := entry{kind: entryTool, text: message.Content, tool: call.Function.Name, failed: toolFailed(message.Content)}
			if call.Function.Name == "run_command" {
				e.command = commandFromCall(call)
			}
			entries = append(entries, e)
		}
	}
	return entries
}

func commandFromCall(call provider.ToolCall) string {
	var args struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
		return ""
	}
	return args.Command
}

func (m *Model) appendDelta(s string) {
	if s == "" {
		return
	}
	if len(m.entries) == 0 {
		m.entries = append(m.entries, entry{kind: entryAssistant, streaming: true})
	}
	last := &m.entries[len(m.entries)-1]
	if last.kind != entryAssistant || !last.streaming {
		m.entries = append(m.entries, entry{kind: entryAssistant, streaming: true})
		last = &m.entries[len(m.entries)-1]
	}
	last.text += s
	m.touch()
}

func (m *Model) finishAssistant() {
	if len(m.entries) == 0 {
		return
	}
	last := &m.entries[len(m.entries)-1]
	if last.kind == entryAssistant && last.streaming {
		last.streaming = false
		last.cacheKey = ""
	}
	m.touch()
}

func (m *Model) finishTool(ev agent.Event) {
	failed := toolFailed(ev.Text)
	for i := len(m.entries) - 1; i >= 0; i-- {
		if m.entries[i].kind == entryTool && m.entries[i].running {
			m.entries[i].text = ev.Text
			m.entries[i].duration = ev.Duration
			m.entries[i].outcome = ev.Outcome
			m.entries[i].failed = failed
			m.entries[i].running = false
			m.entries[i].cacheKey = ""
			m.touch()
			return
		}
	}
	m.entries = append(m.entries, entry{kind: entryTool, text: ev.Text, duration: ev.Duration, failed: failed, outcome: ev.Outcome})
	m.touch()
}

func (m *Model) content() string {
	var b strings.Builder
	previousTool := false
	write := func(view string, isTool bool) {
		if view == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
			if !previousTool || !isTool {
				b.WriteByte('\n')
			}
		}
		b.WriteString(view)
		previousTool = isTool
	}
	for i := 0; i < len(m.entries); {
		e := m.entries[i]
		if !m.expandTools && e.kind == entryTool && !e.running {
			end := i + 1
			for end < len(m.entries) && m.entries[end].kind == entryTool && !m.entries[end].running {
				end++
			}
			write(m.toolSummary(m.entries[i:end]), true)
			i = end
			continue
		}
		write(m.entryView(i), e.kind == entryTool)
		i++
	}
	return b.String()
}

func (m *Model) toolSummary(group []entry) string {
	counts := make(map[string]int)
	var names []string
	var failed, canceled, skipped int
	for _, e := range group {
		switch {
		case e.outcome.State == tools.CommandFailed:
			failed++
		case e.outcome.State == tools.CommandCanceled:
			canceled++
		case e.outcome.State == tools.CommandNotRun:
			skipped++
		case e.outcome.State == "" && e.failed:
			failed++
		}
		name := e.tool
		switch name {
		case "read_file":
			name = "read"
		case "list_files":
			name = "list"
		case "run_command":
			name = "command"
		case "edit_file", "edit_file_batch":
			name = "edit"
		case "preview_multi_file_edit":
			name = "preview"
		case "":
			name = "other"
		}
		if counts[name] == 0 {
			names = append(names, name)
		}
		counts[name]++
	}
	label, prefix := fmt.Sprintf("Tools · %d", len(group)), dimStyle.Render("▸")
	if failed > 0 {
		prefix = failStyle.Render("!")
		label += failStyle.Render(fmt.Sprintf(" · %d failed", failed))
	}
	if canceled > 0 {
		label += fmt.Sprintf(" · %d canceled", canceled)
	}
	if skipped > 0 {
		label += fmt.Sprintf(" · %d not run", skipped)
	}
	label += dimStyle.Render(" · Ctrl+O")
	for _, name := range names {
		label += dimStyle.Render(fmt.Sprintf(" · %s %d", terminal.Safe(name), counts[name]))
	}
	return ansi.Truncate(prefix+" "+label, max(1, m.width), "…")
}

func (m *Model) entryView(index int) string {
	e := &m.entries[index]
	key := fmt.Sprintf("%d\x00%d\x00%s\x00%s\x00%s\x00%t\x00%t\x00%t", e.kind, index, e.text, e.tool, e.command, e.running, e.streaming, m.expandTools)
	if e.cacheWidth == m.width && e.cacheKey == key {
		return e.cache
	}

	var view string
	switch e.kind {
	case entryUser:
		view = userStyle.Render("› You") + "\n" + m.markdown(e.text)
	case entryAssistant:
		if strings.TrimSpace(e.text) == "" {
			view = ""
			break
		}
		view = assistantStyle.Render("● Assistant") + "\n" + m.markdown(e.text)
	case entryTool:
		view = m.toolView(e)
	case entryGitDiff:
		lines := strings.Split(terminal.Safe(e.text), "\n")
		for i, line := range lines {
			lines[i] = styleToolLine(ansi.Truncate(line, max(1, m.width-2), "…"), true)
		}
		view = strings.Join(lines, "\n")
	case entrySystem:
		view = systemStyle.Render("· System") + "\n" + m.markdown(e.text)
	}
	view = strings.TrimRight(view, "\n")
	e.cacheKey, e.cacheWidth, e.cache = key, m.width, view
	return view
}

func (m *Model) toolView(e *entry) string {
	glyph, glyphStyle, label := "●", toolStyle, "running"
	switch {
	case e.running:
		label = "running"
	case e.outcome.State == tools.CommandPassed:
		glyph, glyphStyle, label = "✓", okStyle, e.outcome.Label()
	case e.outcome.State == tools.CommandFailed:
		glyph, glyphStyle, label = "✗", failStyle, e.outcome.Label()
	case e.outcome.State != "":
		glyph, glyphStyle, label = "–", dimStyle, e.outcome.Label()
	case e.failed:
		glyph, glyphStyle, label = "✗", failStyle, "failed"
	default:
		glyph, glyphStyle, label = "✓", okStyle, "done"
	}
	header := glyphStyle.Render(glyph) + " " + toolStyle.Render(terminal.Safe(e.tool))
	if e.tool == "" {
		header = glyphStyle.Render(glyph) + " " + toolStyle.Render("tool")
	}
	if e.command != "" && !m.expandTools {
		command := strings.ReplaceAll(terminal.Safe(e.command), "\n", " ")
		room := m.width - lipgloss.Width(header) - 8
		if room > 12 {
			header += dimStyle.Render("  ") + textStyle.Render(ansi.Truncate(command, room, "…"))
		}
	}
	var meta []string
	if e.toolCount > 0 {
		meta = append(meta, fmt.Sprintf("%d/%d", e.toolIndex, e.toolCount))
	}
	if e.duration > 0 {
		meta = append(meta, e.duration.Round(100*time.Millisecond).String())
	}
	if label != "done" {
		meta = append(meta, label)
	}
	if len(meta) > 0 {
		header += dimStyle.Render("  " + strings.Join(meta, " · "))
	}
	if e.running && e.text == "" {
		return header
	}

	text := e.text
	if m.expandTools && e.command != "" {
		text = "Command:\n" + e.command + "\n\n" + text
	}
	diff := looksLikeDiff(text)
	body, total, truncated := previewToolText(text, 1, 300)
	if m.expandTools {
		body = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		truncated = false
	}
	if body == "" {
		body = "(no output)"
	}
	var b strings.Builder
	b.WriteString(header)
	for i, line := range strings.Split(body, "\n") {
		prefix := "    "
		if i == 0 {
			prefix = "  └ "
		}
		b.WriteString("\n")
		b.WriteString(dimStyle.Render(prefix))
		b.WriteString(styleToolLine(line, diff))
	}
	if truncated {
		shown := strings.Count(body, "\n") + 1
		more := total - shown
		if more < 1 {
			more = 1
		}
		hint := fmt.Sprintf("    … +%d lines · Ctrl+O to expand", more)
		if m.expandTools {
			hint = fmt.Sprintf("    … +%d lines · Ctrl+O to collapse", more)
		}
		b.WriteString("\n" + dimStyle.Render(hint))
	}
	return b.String()
}

func previewToolText(s string, maxLines, maxRunes int) (string, int, bool) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, "\n")
	total := 0
	if s != "" {
		total = strings.Count(s, "\n") + 1
	}
	if s == "" {
		return "", 0, false
	}
	var out []string
	runes := 0
	for _, line := range strings.Split(s, "\n") {
		if len(out) >= maxLines {
			break
		}
		lineRunes := []rune(line)
		if runes+len(lineRunes) > maxRunes {
			line = string(lineRunes[:max(0, maxRunes-runes)])
			out = append(out, line)
			return strings.Join(out, "\n"), total, true
		}
		out = append(out, line)
		runes += len([]rune(line)) + 1
	}
	return strings.Join(out, "\n"), total, len(out) < total
}

func looksLikeDiff(s string) bool {
	lines := strings.Split(strings.TrimLeft(s, "\n"), "\n")
	for i := 0; i+1 < len(lines); i++ {
		if strings.HasPrefix(lines[i], "--- ") && strings.HasPrefix(lines[i+1], "+++ ") {
			return true
		}
	}
	return false
}

func styleToolLine(line string, diff bool) string {
	safe := terminal.Safe(line)
	if strings.HasPrefix(safe, "Error:") {
		return failStyle.Render(safe)
	}
	if !diff {
		return textStyle.Render(safe)
	}
	switch {
	case strings.HasPrefix(safe, "+++") || strings.HasPrefix(safe, "---"):
		return dimStyle.Render(safe)
	case strings.HasPrefix(safe, "+"):
		return diffAddStyle.Render(safe)
	case strings.HasPrefix(safe, "-"):
		return diffDelStyle.Render(safe)
	case strings.HasPrefix(safe, "@@"):
		return diffHunkStyle.Render(safe)
	default:
		return textStyle.Render(safe)
	}
}

// markdown renders sanitized text through glamour, caching the renderer by width.
func (m *Model) markdown(s string) string {
	s = terminal.Safe(s)
	if strings.TrimSpace(s) == "" {
		return ""
	}
	width := min(120, max(2, m.width-2))
	if m.md == nil || m.mdWidth != width {
		style := styles.DarkStyleConfig
		inlineColor := "117"
		style.Code.Color = &inlineColor
		style.Code.BackgroundColor = nil
		style.Code.Prefix, style.Code.Suffix = "", ""
		style.CodeBlock.Chroma = nil
		style.CodeBlock.Theme = "kero-readable"
		renderer, err := glamour.NewTermRenderer(
			glamour.WithStyles(style),
			glamour.WithWordWrap(width),
		)
		if err != nil {
			return s
		}
		m.md, m.mdWidth = renderer, width
	}
	prepared, tables := m.prepareTables(stripHeadingMarkers(s))
	out, err := m.md.Render(prepared)
	if err != nil {
		return s
	}
	out = m.restoreTables(out, tables, width)
	return ansi.Hardwrap(strings.Trim(out, "\n"), width, true)
}

// welcomeView renders the empty-session screen, centered in the transcript area.
func (m *Model) welcomeView(height int) string {
	heading := titleStyle.Render("Kero") + "  " + dimStyle.Render("local coding assistant")
	if height < 12 || m.width < 48 {
		content := heading + "\n\n" + dimStyle.Render("/help shows commands. Ctrl+D twice to exit.")
		return fitLines(lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, content), height)
	}
	contentWidth := min(96, max(60, m.width/2), m.width-8)
	lines := []string{
		heading,
		"",
		welcomeField("Workspace", shortPath(m.root), contentWidth),
		welcomeField("Session", shortID(m.sess.ID()), contentWidth),
		welcomeField("Model", m.modelLabel(), contentWidth),
		welcomeField("Permission", m.permission, contentWidth),
		"",
		dimStyle.Render("/help shows commands. Ctrl+D twice to exit."),
	}
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("62")).
		Padding(1, 2).
		Width(contentWidth).
		Render(strings.Join(lines, "\n"))
	return fitLines(lipgloss.Place(m.width, height, lipgloss.Center, lipgloss.Center, box), height)
}

func welcomeField(label, value string, width int) string {
	value = ansi.Truncate(terminal.Safe(value), width-16, "…")
	return dimStyle.Render(fmt.Sprintf("%-14s", label)) + textStyle.Render(value)
}

func fitLines(s string, height int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

// stripHeadingMarkers removes leading # markers from ATX headings so glamour
// does not print the literal "## " prefix, while leaving fenced code untouched.
func stripHeadingMarkers(s string) string {
	lines := strings.Split(s, "\n")
	inFence := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		rest := strings.TrimLeft(line, " ")
		if len(line)-len(rest) > 3 || !strings.HasPrefix(rest, "#") {
			continue
		}
		level := 0
		for level < len(rest) && rest[level] == '#' {
			level++
		}
		if level > 6 || level == len(rest) || rest[level] != ' ' {
			continue
		}
		text := strings.TrimSpace(rest[level:])
		text = strings.TrimRight(text, "# ")
		if text == "" {
			continue
		}
		lines[i] = strings.Repeat(" ", len(line)-len(rest)) + "**" + text + "**"
	}
	return strings.Join(lines, "\n")
}
