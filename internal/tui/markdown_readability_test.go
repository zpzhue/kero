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
