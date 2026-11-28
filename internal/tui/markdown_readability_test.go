package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMarkdownReadableCodeAndWideLines(t *testing.T) {
	m := testModel(t)
	m.width = 32
	for _, source := range []string{
		"Use `内联代码` and `inline code`.",
		"```go\nfunc main() {\n  架构 → 服务\n}\n```",
		"```unknown-language\n架构 → 服务\n```",
		"```\n架构 → 服务\n```",
		"- 这是没有空格的中文长句这是没有空格的中文长句这是没有空格的中文长句",
		"| 名称 | 说明 |\n| --- | --- |\n| 服务 | 中文内容 |",
	} {
		out := m.markdown(source)
		if strings.Contains(out, "\x1b[48;") || strings.Contains(out, "\x1b[41m") {
			t.Errorf("unexpected background in rendering %q: %q", source, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if width := ansi.StringWidth(line); width > m.width-2 {
				t.Errorf("line width %d exceeds available width: %q", width, line)
			}
		}
		if strings.Contains(source, "架构 → 服务") && !strings.Contains(ansi.Strip(out), "架构 → 服务") {
			t.Errorf("diagram content missing: %q", out)
		}
	}
}

func TestMarkdownStreamingKeepsCodeContent(t *testing.T) {
	m := testModel(t)
	m.appendDelta("```go\nfunc main() {\n")
	before := ansi.Strip(m.entryView(0))
	m.appendDelta("println(\"你好\")\n}\n```")
	m.finishAssistant()
	after := ansi.Strip(m.entryView(0))
	if !strings.Contains(before, "func main()") || !strings.Contains(after, "你好") || !strings.Contains(after, "func main()") {
		t.Fatalf("streamed code missing: before=%q after=%q", before, after)
	}
}

func TestMarkdownTableRowsAndNarrowFallback(t *testing.T) {
	source := "| 名称 | Description |\n| :--- | ---: |\n| 服务 | first<br>第二行 |\n| 客户 | another long value |"
	for _, width := range []int{60, 24, 9} {
		m := testModel(t)
		m.width = width
		out := ansi.Strip(m.markdown(source))
		flat := strings.NewReplacer("\n", "", " ", "", "│", "", "─", "", "┼", "").Replace(out)
		for _, want := range []string{"名称", "Description", "服务", "first", "第二行", "客户", "anotherlongvalue"} {
			if !strings.Contains(flat, want) {
				t.Errorf("width %d missing %q: %q", width, want, out)
			}
		}
		if width > 9 && strings.Count(out, "┼") < 2 {
			t.Errorf("width %d lacks row boundaries: %q", width, out)
		}
		if width == 60 {
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "first") && strings.Contains(line, "第二行") {
					t.Errorf("explicit cell line break was lost: %q", out)
				}
			}
		}
		for _, line := range strings.Split(out, "\n") {
			if ansi.StringWidth(line) > width-2 {
				t.Errorf("width %d has overflowing line: %q", width, line)
			}
		}
	}
}

func TestMarkdownTableStreamingAndSurroundingCode(t *testing.T) {
	m := testModel(t)
	m.width = 36
	m.appendDelta("before\n\n| 名称 | Value |\n| --- | --- |\n| 服务 | one")
	before := ansi.Strip(m.entryView(0))
	m.appendDelta("<br>two |\n\n```\n| not | a table |\n```")
	m.finishAssistant()
	after := ansi.Strip(m.entryView(0))
	for _, want := range []string{"before", "服务", "one", "two", "| not | a table |"} {
		if !strings.Contains(after, want) {
			t.Errorf("streamed output missing %q: %q", want, after)
		}
	}
	if !strings.Contains(before, "服务") {
		t.Fatalf("partial table missing: %q", before)
	}
}

func TestMarkdownTablePreservesNestedTextAndLiteralCode(t *testing.T) {
	m := testModel(t)
	m.width = 55
	source := "> | Name | 内容 |\n> | --- | --- |\n> | `a<br>b` | 中文 |\n\nAfter **table**.\n\n```\n| not | a table |\n```"
	out := ansi.Strip(m.markdown(source))
	for _, want := range []string{"a<br>b", "中文", "After", "table", "| not | a table |"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q: %q", want, out)
		}
	}
}

func TestMarkdownTableReferenceLinksKeepDestination(t *testing.T) {
	m := testModel(t)
	m.width = 100
	source := "| Name | Link |\n| --- | --- |\n| 服务 | [manual][guide] |\n\n[guide]: https://example.com/manual"
	out := ansi.Strip(m.markdown(source))
	if !strings.Contains(out, "manual") || !strings.Contains(out, "https://example.com/manual") {
		t.Fatalf("table reference link lost its destination: %q", out)
	}
}

func TestMarkdownTableOuterBordersAlignWithWideCells(t *testing.T) {
	for _, width := range []int{24, 60} {
		m := testModel(t)
		m.width = width
		rendered := m.markdown("| 名称 | Value |\n| --- | --- |\n| **服务** | first<br>第二行 |\n| 客户 | another long value |")
		var lines []string
		for _, line := range strings.Split(rendered, "\n") {
			if line = strings.TrimSpace(ansi.Strip(line)); line != "" {
				lines = append(lines, line)
			}
		}
		if len(lines) < 7 || !strings.HasPrefix(lines[0], "┌") || !strings.HasSuffix(lines[0], "┐") || !strings.HasPrefix(lines[len(lines)-1], "└") || !strings.HasSuffix(lines[len(lines)-1], "┘") {
			t.Fatalf("width %d: missing table frame: %q", width, lines)
		}
		frameWidth := ansi.StringWidth(lines[0])
		for _, line := range lines {
			if ansi.StringWidth(line) != frameWidth {
				t.Errorf("width %d: frame is misaligned: %q", width, lines)
			}
			if !strings.ContainsRune("┌├└│", []rune(line)[0]) || !strings.ContainsRune("┐┤┘│", []rune(line)[len([]rune(line))-1]) {
				t.Errorf("width %d: missing side border: %q", width, line)
			}
		}
		if frameWidth > width-2 || !strings.Contains(strings.Join(lines, "\n"), "├") {
			t.Errorf("width %d: invalid row boundaries: %q", width, lines)
		}
	}
}
