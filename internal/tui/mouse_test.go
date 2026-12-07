package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func mouseHistory(t *testing.T) *Model {
	t.Helper()
	m := testModel(t)
	m.entries = []entry{{kind: entryUser, text: strings.Repeat("history line\n\n", 100)}}
	m.View()
	return m
}

func mouseEvent(action tea.MouseAction, button tea.MouseButton, x, y int) tea.MouseMsg {
	return tea.MouseMsg{Action: action, Button: button, X: x, Y: y}
}

func TestMouseWheelFollowAndRegions(t *testing.T) {
	m := mouseHistory(t)
	bottom := m.scroll.YOffset
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelUp, 1, 1))
	if m.scroll.YOffset >= bottom || m.follow {
		t.Fatal("wheel up did not pause following")
	}
	old := m.scroll.YOffset
	m.addSystem("new content")
	m.View()
	if m.scroll.YOffset != old {
		t.Fatalf("new content moved history viewport: got %d, want %d (follow %v)", m.scroll.YOffset, old, m.follow)
	}
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelDown, 1, m.height-1))
	if m.scroll.YOffset != old {
		t.Fatal("wheel outside transcript scrolled")
	}
	for !m.scroll.AtBottom() {
		m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelDown, 1, 1))
	}
	if !m.follow {
		t.Fatal("reaching bottom did not restore following")
	}
	m.addSystem("another line")
	m.View()
	if !m.scroll.AtBottom() {
		t.Fatal("following did not keep bottom visible")
	}
}

func TestMouseDragTicksStopAndReverse(t *testing.T) {
	m := mouseHistory(t)
	bottom := m.scroll.YOffset
	before := m.View()
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonLeft, 1, 2))
	_, cmd := m.Update(mouseEvent(tea.MouseActionMotion, tea.MouseButtonLeft, 1, 0))
	if cmd == nil || m.follow {
		t.Fatal("edge drag did not begin scrolling")
	}
	first := m.scroll.YOffset
	if bottom-first != 3 || m.View() == before {
		t.Fatal("top edge did not immediately scroll three visible lines")
	}
	_, next := m.Update(cmd())
	if next == nil || first-m.scroll.YOffset != 3 {
		t.Fatal("drag did not continue scrolling three lines per tick")
	}
	m.Update(mouseEvent(tea.MouseActionMotion, tea.MouseButtonLeft, 1, 2))
	old := m.scroll.YOffset
	m.Update(next())
	if m.scroll.YOffset != old {
		t.Fatal("stale timer scrolled after leaving edge")
	}
	_, down := m.Update(mouseEvent(tea.MouseActionMotion, tea.MouseButtonLeft, 1, m.height-1))
	if down == nil || m.scroll.YOffset-old != 3 {
		t.Fatal("bottom edge did not immediately scroll three lines")
	}
	old = m.scroll.YOffset
	_, downNext := m.Update(down())
	if downNext == nil || m.scroll.YOffset-old != 3 || !m.follow {
		t.Fatal("bottom edge did not continue scrolling and resume following")
	}
	m.Update(mouseEvent(tea.MouseActionRelease, tea.MouseButtonNone, 1, m.height-1))
	old = m.scroll.YOffset
	m.Update(downNext())
	if m.scroll.YOffset != old {
		t.Fatal("stale timer scrolled after release")
	}
}

func TestMouseApprovalPanelResizeAndCancellation(t *testing.T) {
	m := mouseHistory(t)
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonLeft, 1, 2))
	_, cmd := m.Update(mouseEvent(tea.MouseActionMotion, tea.MouseButtonLeft, 1, 0))
	m.Update(confirmRequestMsg{prompt: "approve?", reply: make(chan bool, 1)})
	old := m.scroll.YOffset
	m.Update(cmd())
	if m.scroll.YOffset != old || m.confirm == nil {
		t.Fatal("stale drag scrolled the transcript or closed the approval")
	}
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelUp, 1, 1))
	if m.scroll.YOffset >= old || m.confirm == nil {
		t.Fatal("wheel above the panel should scroll the transcript without dismissing the approval")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonLeft, 1, 2))
	_, cmd = m.Update(mouseEvent(tea.MouseActionMotion, tea.MouseButtonLeft, 1, 0))
	m.Update(tea.WindowSizeMsg{Width: 10, Height: 5})
	old = m.scroll.YOffset
	m.Update(cmd())
	if m.scroll.YOffset != old || m.dragging {
		t.Fatal("resize did not cancel drag")
	}
	m.View()
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonLeft, 1, 0))
	m.Update(tea.BlurMsg{})
	if m.dragging {
		t.Fatal("focus loss did not cancel drag")
	}
}

func TestMouseDoesNotInterceptPickerOrSlashMenu(t *testing.T) {
	m := mouseHistory(t)
	m.picker = &sessionPicker{}
	before := m.scroll.YOffset
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelUp, 1, 1))
	if m.scroll.YOffset != before || m.picker == nil {
		t.Fatal("mouse affected picker or transcript")
	}
	m.picker = nil
	m.input.SetValue("/")
	m.View()
	before = m.scroll.YOffset
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelUp, 1, m.scroll.Height))
	if m.scroll.YOffset != before || m.input.Value() != "/" {
		t.Fatal("mouse outside transcript affected slash input or transcript")
	}
}

func TestMouseCaptureDefaultsOnAndToggles(t *testing.T) {
	m := mouseHistory(t)
	if !m.mouseEnabled {
		t.Fatal("mouse capture was not enabled by default")
	}
	m.dragging = true
	_, disable := m.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	if m.mouseEnabled || m.dragging || disable == nil || reflect.TypeOf(disable()) != reflect.TypeOf(tea.DisableMouse()) {
		t.Fatal("Ctrl+G did not disable mouse capture and cancel drag")
	}
	before := m.scroll.YOffset
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelUp, 1, 1))
	if m.scroll.YOffset != before {
		t.Fatal("disabled mouse capture still scrolled")
	}
	_, enable := m.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	if !m.mouseEnabled || enable == nil || reflect.TypeOf(enable()) != reflect.TypeOf(tea.EnableMouseCellMotion()) {
		t.Fatal("Ctrl+G did not re-enable mouse capture")
	}
	m.Update(mouseEvent(tea.MouseActionPress, tea.MouseButtonWheelUp, 1, 1))
	if m.scroll.YOffset >= before {
		t.Fatal("re-enabled mouse capture did not scroll")
	}
}

func TestTranscriptFollowsWhenComposerLayoutChanges(t *testing.T) {
	m := mouseHistory(t)
	if !m.scroll.AtBottom() {
		t.Fatal("history did not start at bottom")
	}
	m.input.SetValue("/")
	m.View()
	if !m.scroll.AtBottom() {
		t.Fatal("opening the slash menu moved the viewport away from the bottom")
	}
	m.input.SetValue("")
	m.View()
	if !m.scroll.AtBottom() || m.scroll.PastBottom() {
		t.Fatal("closing the slash menu left the viewport beyond the bottom")
	}
}
