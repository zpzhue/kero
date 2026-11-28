package tui

import (
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// TestProgramStartsAndQuits exercises the real Bubble Tea loop with a pipe as
// input and a buffer as output, so the rendered screen is observed.
func TestProgramStartsAndQuits(t *testing.T) {
	m := testModel(t)
	in, write := io.Pipe()
	var out strings.Builder
	program := newProgram(m, tea.WithInput(in), tea.WithOutput(&out))

	done := make(chan error, 1)
	go func() {
		_, err := program.Run()
		done <- err
	}()
	program.Send(tea.WindowSizeMsg{Width: 100, Height: 30})
	time.Sleep(100 * time.Millisecond)
	if _, err := io.WriteString(write, "/exit\r"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		program.Quit()
		t.Fatal("program did not exit after /exit")
	}

	screen := out.String()
	if !strings.Contains(screen, "\x1b[?1002h") || !strings.Contains(screen, "\x1b[?1002l") {
		t.Fatal("program did not enable mouse tracking at startup and disable it on exit")
	}
	for _, want := range []string{"Kero", "test-model", "/help shows commands."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("screen missing %q:\n%q", want, screen)
		}
	}
}

// Exercise the input parser and program loop, not just direct model updates.
func TestProgramReceivesMouseWheelFromTerminal(t *testing.T) {
	m := mouseHistory(t)
	initial := m.scroll.YOffset
	in, input := io.Pipe()
	defer input.Close()
	var out strings.Builder
	received := make(chan struct{}, 1)
	program := newProgram(m, tea.WithInput(in), tea.WithOutput(&out), tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		if _, ok := msg.(tea.MouseMsg); ok {
			received <- struct{}{}
		}
		return msg
	}))
	done := make(chan error, 1)
	go func() { _, err := program.Run(); done <- err }()
	defer program.Quit()
	if _, err := io.WriteString(input, "\x1b[<64;2;2M"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-received:
	case <-time.After(3 * time.Second):
		t.Fatal("terminal mouse sequence was not delivered")
	}
	program.Quit()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("program did not quit")
	}
	if m.scroll.YOffset >= initial || m.follow {
		t.Fatal("terminal wheel sequence did not scroll history")
	}
}
