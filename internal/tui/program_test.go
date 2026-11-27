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
	program := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(&out), tea.WithAltScreen())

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
	for _, want := range []string{"Kero", "test-model", "/help shows commands."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("screen missing %q:\n%q", want, screen)
		}
	}
}
