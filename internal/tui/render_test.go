package tui

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/modelinfo"
	"kero/internal/provider"
	"kero/internal/session"
)

func tempConfig(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", t.TempDir())
	case "darwin":
		t.Setenv("HOME", t.TempDir())
	default:
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
}

func testModel(t *testing.T) *Model {
	t.Helper()
	tempConfig(t)
	sess, _, err := session.Open("", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	m := New(Options{
		Config:     &config.Config{Model: "test-model"},
		Session:    sess,
		Root:       `C:\work`,
		Permission: "ask",
	})
	m.width, m.height = 100, 30
	return m
}

func TestViewUsesEnglishChromeAndMarkdown(t *testing.T) {
	m := testModel(t)
	m.entries = []entry{
		{kind: entryUser, text: "hello **world**"},
		{kind: entryAssistant, text: "# Answer\n\nUse `go build`."},
		{kind: entryTool, tool: "run_command", command: "go test ./...", text: "ok", toolIndex: 1, toolCount: 1},
	}
	view := m.View()
	for _, want := range []string{"You", "Assistant", "Tools · 1", "command 1", "Answer", "test-model", "ask"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"会话", "模型", "权限", "正在等待", "输入消息"} {
		if strings.Contains(view, unwanted) {
			t.Fatalf("view contains Chinese chrome %q:\n%s", unwanted, view)
		}
	}
}

func TestEmptyViewShowsWelcome(t *testing.T) {
	m := testModel(t)
	view := m.View()
	for _, want := range []string{"Kero", "local coding assistant", "Workspace", "Session", "/help shows commands.", "test-model", "ask"} {
		if !strings.Contains(view, want) {
			t.Fatalf("welcome view missing %q:\n%s", want, view)
		}
	}
}

func TestContextProgressUsesModelWindow(t *testing.T) {
	m := testModel(t)
	m.busy = true
	m.turnLimits = modelinfo.Limits{Window: 1000, Source: "gateway"}
	m.contextBytes = 500
	if got := m.contextProgress(); got != "context ~[█████░░░░░] 500/1.0k (gateway)" {
		t.Fatalf("progress = %q", got)
	}
	m.contextBytes = 2000
	if got := m.contextProgress(); got != "context ~[██████████] 2.0k/1.0k (gateway)" {
		t.Fatalf("overflow progress = %q", got)
	}
}

func TestContextUsesSelectedProfileWhenIdleAndRoutedProfileWhenBusy(t *testing.T) {
	m := testModel(t)
	m.cfg = &config.Config{
		DefaultProfile: "first",
		Profiles: map[string]config.Profile{
			"first":  {BaseURL: "https://example.com", Model: "one", ContextTokens: 4000},
			"second": {BaseURL: "https://example.com", Model: "two", ContextTokens: 8000},
		},
	}
	m.contextBytes = 2000
	if got := m.contextProgress(); !strings.Contains(got, "2.0k/4.0k (config)") {
		t.Fatalf("default profile progress = %q", got)
	}
	m.manualProfile = "second"
	if got := m.contextProgress(); !strings.Contains(got, "2.0k/8.0k (config)") {
		t.Fatalf("selected profile progress = %q", got)
	}
	m.busy = true
	m.turnLabel = "first (one)"
	m.turnLimits = modelinfo.Limits{Window: 16000, Source: "gateway"}
	if got := m.modelLabel(); got != "first (one)" {
		t.Fatalf("busy model = %q", got)
	}
	if got := m.contextProgress(); !strings.Contains(got, "2.0k/16.0k (gateway)") {
		t.Fatalf("busy progress = %q", got)
	}
	m.busy = false
	if got := m.modelLabel(); got != "second (two)" {
		t.Fatalf("idle model = %q", got)
	}
	if got := m.contextProgress(); !strings.Contains(got, "2.0k/8.0k (config)") {
		t.Fatalf("idle progress = %q", got)
	}
}

func TestConfirmViewShowsPromptAndEnglishKeys(t *testing.T) {
	m := testModel(t)
	m.confirm = &confirmRequest{prompt: "Run command in C:\\work:\ngo test ./...", reply: make(chan bool, 1)}
	view := m.View()
	for _, want := range []string{"Approve command?", "Run command in", "go test ./...", "Allow once", "› Deny", "↑/↓ · Enter · Esc"} {
		if !strings.Contains(view, want) {
			t.Fatalf("confirm view missing %q:\n%s", want, view)
		}
	}
}

func TestHistoryEntriesLinkToolCalls(t *testing.T) {
	call := provider.ToolCall{ID: "c1", Function: provider.FunctionCall{Name: "run_command", Arguments: `{"command":"echo hi"}`}}
	entries := historyEntries([]provider.Message{
		{Role: "user", Content: "run it"},
		{Role: "assistant", ToolCalls: []provider.ToolCall{call}},
		{Role: "tool", ToolCallID: "c1", Content: "hi"},
	})
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	tool := entries[1]
	if tool.kind != entryTool || tool.tool != "run_command" || tool.command != "echo hi" || tool.text != "hi" {
		t.Fatalf("tool entry = %#v", tool)
	}
}

func TestResumeHistoryIsRendered(t *testing.T) {
	m := testModel(t)
	m.entries = historyEntries([]provider.Message{
		{Role: "user", Content: "earlier question"},
		{Role: "assistant", Content: "earlier **answer**"},
	})
	m.touch()
	view := m.View()
	for _, want := range []string{"earlier", "answer"} {
		if !strings.Contains(view, want) {
			t.Fatalf("resumed view missing %q:\n%s", want, view)
		}
	}
}

func TestViewFillsTerminalHeight(t *testing.T) {
	m := testModel(t)
	check := func(name, view string) {
		t.Helper()
		if got := lipgloss.Height(view); got != m.height {
			t.Fatalf("%s view has %d lines, want %d", name, got, m.height)
		}
	}
	check("empty", m.View())
	m.entries = historyEntries([]provider.Message{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hi"},
	})
	m.touch()
	check("chat", m.View())
	m.confirm = &confirmRequest{prompt: "Run command?", reply: make(chan bool, 1)}
	check("confirm", m.View())
	m.confirm = nil
	m.picker = &sessionPicker{items: []session.Summary{{ID: "abcdef123456", Updated: time.Now()}}}
	check("picker", m.View())
}

func TestStripHeadingMarkersLeavesCodeFences(t *testing.T) {
	in := "## Plan\n\ntext\n\n```\n## not a heading\n```\n"
	out := stripHeadingMarkers(in)
	if strings.Contains(out, "## Plan") {
		t.Fatalf("heading marker not stripped: %q", out)
	}
	if !strings.Contains(out, "## not a heading") {
		t.Fatalf("fenced code changed: %q", out)
	}
	if !strings.Contains(out, "**Plan**") {
		t.Fatalf("heading not converted: %q", out)
	}
}

func TestLooksLikeDiffFindsEmbeddedPreview(t *testing.T) {
	if !looksLikeDiff("Edit applied.\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-a\n+b\n") {
		t.Fatal("embedded diff not detected")
	}
	if looksLikeDiff("read_file output\n- a list item\n+ another") {
		t.Fatal("plain output misdetected as a diff")
	}
}

func TestToolViewNormalizesCRLFBeforeSplittingLines(t *testing.T) {
	m := testModel(t)
	m.entries = []entry{{kind: entryTool, tool: "run_command", text: "first\r\nsecond\r\nstandalone\rprogress"}}
	m.expandTools = true
	view := m.View()
	if strings.Contains(view, `first\r`) || strings.Contains(view, `second\r`) || !strings.Contains(view, `standalone\rprogress`) {
		t.Fatalf("incorrect carriage return rendering: %q", view)
	}
}

func TestCompactAndExpandedRestoredToolOutput(t *testing.T) {
	m := testModel(t)
	output := strings.Repeat("line\n", 450) + "Error: exit status 1"
	call := provider.ToolCall{ID: "c", Function: provider.FunctionCall{Name: "run_command", Arguments: `{"command":"echo hello"}`}}
	m.entries = historyEntries([]provider.Message{{Role: "assistant", ToolCalls: []provider.ToolCall{call}}, {Role: "tool", ToolCallID: "c", Content: output}})
	compact := m.content()
	if !strings.Contains(compact, "failed") || !strings.Contains(compact, "Ctrl+O") || strings.Contains(compact, "exit status 1") {
		t.Fatalf("unexpected compact view: %s", compact)
	}
	m.expandTools = true
	expanded := m.content()
	if !strings.Contains(expanded, "exit status 1") || !strings.Contains(expanded, "echo hello") {
		t.Fatal("expanded view omitted command or complete result")
	}
}

func TestConsecutiveToolsStayCompactAndKeepFailureDetails(t *testing.T) {
	m := testModel(t)
	m.entries = []entry{
		{kind: entryTool, tool: "search", text: "first\nsecond"},
		{kind: entryTool, tool: "read_file", text: "Error: missing\nmore detail", failed: true},
	}
	compact := m.content()
	if strings.Contains(compact, "first") || strings.Contains(compact, "second") || !strings.Contains(compact, "Tools · 2") || !strings.Contains(compact, "1 failed") || !strings.Contains(compact, "Ctrl+O") {
		t.Fatalf("compact output lost status or preview: %s", compact)
	}
	if strings.Contains(compact, "\n") {
		t.Fatalf("consecutive tool output has a blank separator: %s", compact)
	}
	m.expandTools = true
	expanded := m.content()
	if !strings.Contains(expanded, "second") || !strings.Contains(expanded, "more detail") {
		t.Fatalf("expanded output lost details: %s", expanded)
	}
}

func TestStreamingToolFailureKeepsExpandableResult(t *testing.T) {
	m := testModel(t)
	m.Update(toolStartMsg(agent.Event{Tool: "run_command", Command: "example"}))
	m.Update(toolOutputMsg("working\nmore output\n"))
	if view := m.content(); !strings.Contains(view, "running") || !strings.Contains(view, "working") {
		t.Fatalf("streaming output missing: %s", view)
	}
	m.Update(toolResultMsg(agent.Event{Text: "working\nmore output\nError: exit status 1"}))
	if view := m.content(); !strings.Contains(view, "failed") || !strings.Contains(view, "Ctrl+O") {
		t.Fatalf("failed output missing status or expansion: %s", view)
	}
	m.expandTools = true
	if view := m.content(); !strings.Contains(view, "Error: exit status 1") || !strings.Contains(view, "more output") {
		t.Fatalf("expanded output missing failure: %s", view)
	}
}
