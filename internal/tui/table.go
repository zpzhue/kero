package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	tableast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// tablePlaceholder preserves the surrounding Markdown while the normal renderer
// processes lists, quotes, reference definitions and every non-table block.
type tablePlaceholder struct {
	marker     string
	rows       [][]string
	align      []tableast.Alignment
	references string
}

func (m *Model) prepareTables(source string) (string, []tablePlaceholder) {
	if !strings.Contains(source, "|") {
		return source, nil
	}
	markdownParser := goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()
	data := []byte(source)
	context := parser.NewContext()
	doc := markdownParser.Parse(text.NewReader(data), parser.WithContext(context))
	var definitions strings.Builder
	for _, ref := range context.References() {
		label := strings.NewReplacer("\\", "\\\\", "]", "\\]").Replace(string(ref.Label()))
		destination := strings.NewReplacer("\\", "\\\\", ">", "\\>").Replace(string(ref.Destination()))
		definitions.WriteString("\n[" + label + "]: <" + destination + ">\n")
	}
	type replacement struct {
		start, end int
		prefix     string
		table      tablePlaceholder
	}
	var replacements []replacement
	marker := rune(0xe000)
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || node.Kind() != tableast.KindTable {
			return ast.WalkContinue, nil
		}
		table := node.(*tableast.Table)
		header := table.FirstChild()
		if header == nil || header.FirstChild() == nil || header.FirstChild().Lines().Len() == 0 {
			return ast.WalkSkipChildren, nil
		}
		start := header.FirstChild().Lines().At(0).Start
		lineStart := strings.LastIndex(source[:start], "\n") + 1
		prefix := source[lineStart:start]
		if i := strings.LastIndex(prefix, "|"); i >= 0 {
			prefix = prefix[:i]
		}
		end := lineStart
		for i := 0; i < table.ChildCount()+1 && end < len(source); i++ {
			if n := strings.IndexByte(source[end:], '\n'); n >= 0 {
				end += n + 1
			} else {
				end = len(source)
			}
		}
		for strings.ContainsRune(source, marker) {
			marker++
		}
		item := tablePlaceholder{marker: string(marker), align: table.Alignments, references: definitions.String()}
		marker++
		for row := table.FirstChild(); row != nil; row = row.NextSibling() {
			var cells []string
			for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
				cells = append(cells, tableCellSource(cell, data, item.marker))
			}
			item.rows = append(item.rows, cells)
		}
		replacements = append(replacements, replacement{lineStart, end, prefix, item})
		return ast.WalkSkipChildren, nil
	})
	var b strings.Builder
	var tables []tablePlaceholder
	pos := 0
	for _, r := range replacements {
		if r.start < pos {
			continue
		}
		b.WriteString(source[pos:r.start])
		b.WriteString(r.prefix)
		b.WriteString(r.table.marker)
		b.WriteByte('\n')
		pos = r.end
		tables = append(tables, r.table)
	}
	b.WriteString(source[pos:])
	return b.String(), tables
}

// Convert HTML line breaks only when the Markdown parser identifies them as
// raw HTML; a literal <br> inside a code span remains literal.
func tableCellSource(cell ast.Node, source []byte, marker string) string {
	if cell.Lines().Len() == 0 {
		return ""
	}
	segment := cell.Lines().At(0)
	value := string(segment.Value(source))
	type span struct{ start, end int }
	var breaks []span
	_ = ast.Walk(cell, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if raw, ok := n.(*ast.RawHTML); ok && raw.Segments.Len() == 1 {
			s := raw.Segments.At(0)
			v := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(string(s.Value(source))), " ", ""))
			if v == "<br>" || v == "<br/>" {
				breaks = append(breaks, span{s.Start - segment.Start, s.Stop - segment.Start})
			}
		}
		return ast.WalkContinue, nil
	})
	for i := len(breaks) - 1; i >= 0; i-- {
		s := breaks[i]
		if s.start >= 0 && s.end <= len(value) {
			value = value[:s.start] + marker + value[s.end:]
		}
	}
	return value
}

func (m *Model) renderTable(t tablePlaceholder, width int) string {
	if len(t.rows) == 0 || len(t.align) == 0 {
		return ""
	}
	cols := len(t.align)
	rows := make([][]string, len(t.rows))
	widths := make([]int, cols)
	for i, row := range t.rows {
		rows[i] = make([]string, cols)
		for j := range cols {
			if j < len(row) {
				out, err := m.md.Render(row[j] + "\n" + t.references)
				if err != nil {
					out = row[j]
				}
				out = strings.ReplaceAll(out, t.marker, "\n")
				lines := strings.Split(out, "\n")
				for len(lines) > 0 && strings.TrimSpace(ansi.Strip(lines[0])) == "" {
					lines = lines[1:]
				}
				for len(lines) > 0 && strings.TrimSpace(ansi.Strip(lines[len(lines)-1])) == "" {
					lines = lines[:len(lines)-1]
				}
				for k, line := range lines {
					plain := ansi.Strip(line)
					left := min(2, len(plain)-len(strings.TrimLeft(plain, " ")))
					right := ansi.StringWidth(strings.TrimRight(plain, " "))
					lines[k] = ansi.Cut(line, left, max(left, right))
				}
				rows[i][j] = strings.Join(lines, "\n")
			}
			for _, line := range strings.Split(rows[i][j], "\n") {
				widths[j] = max(widths[j], ansi.StringWidth(line))
			}
			widths[j] = max(widths[j], 2)
		}
	}
	// At widths too small for borders and one wide character per column,
	// display labelled cells sequentially. No cell is truncated.
	if width < cols*2+(cols-1)*3+4 {
		var out []string
		for i, row := range rows {
			if i > 1 {
				out = append(out, strings.Repeat("─", max(1, width)))
			}
			for j, value := range row {
				if i > 0 && rows[0][j] != "" {
					value = rows[0][j] + ": " + value
				}
				out = append(out, ansi.Hardwrap(value, max(2, width), true))
			}
		}
		return strings.Join(out, "\n")
	}
	available := width - (cols-1)*3 - 4
	total := 0
	for _, w := range widths {
		total += w
	}
	for total > available {
		largest := 0
		for i := 1; i < cols; i++ {
			if widths[i] > widths[largest] {
				largest = i
			}
		}
		widths[largest]--
		total--
	}
	parts := make([]string, cols)
	for i, w := range widths {
		parts[i] = strings.Repeat("─", w)
	}
	border := func(left, middle, right string) string {
		return left + "─" + strings.Join(parts, "─"+middle+"─") + "─" + right
	}
	out := []string{border("┌", "┬", "┐")}
	for rowIndex, row := range rows {
		if rowIndex > 0 {
			out = append(out, border("├", "┼", "┤"))
		}
		lines := make([][]string, cols)
		height := 1
		for i, cell := range row {
			lines[i] = strings.Split(ansi.Hardwrap(cell, widths[i], true), "\n")
			height = max(height, len(lines[i]))
		}
		for line := range height {
			parts := make([]string, cols)
			for col := range cols {
				value := ""
				if line < len(lines[col]) {
					value = lines[col][line]
				}
				padding := max(0, widths[col]-ansi.StringWidth(value))
				left := 0
				switch t.align[col] {
				case tableast.AlignRight:
					left = padding
				case tableast.AlignCenter:
					left = padding / 2
				}
				parts[col] = strings.Repeat(" ", left) + value + strings.Repeat(" ", padding-left)
			}
			out = append(out, "│ "+strings.Join(parts, " │ ")+" │")
		}
	}
	out = append(out, border("└", "┴", "┘"))
	return strings.Join(out, "\n")
}

func (m *Model) restoreTables(rendered string, tables []tablePlaceholder, width int) string {
	lines := strings.Split(rendered, "\n")
	for i, line := range lines {
		for _, table := range tables {
			at := strings.Index(line, table.marker)
			if at < 0 {
				continue
			}
			before := line[:at]
			room := max(2, width-ansi.StringWidth(before))
			body := m.renderTable(table, room)
			lines[i] = before + strings.ReplaceAll(body, "\n", "\x1b[0m\n"+before) + "\x1b[0m"
			break
		}
	}
	return strings.Join(lines, "\n")
}
