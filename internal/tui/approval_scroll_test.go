package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestApprovalScrollShowsLongWrappedContent(t *testing.T) {
	m := testModel(t)
	m.width, m.height = 30, 14
	reply := make(chan bool, 1)
	m.confirm = &confirmRequest{prompt: strings.Repeat("0123456789", 20) + "\nENDMARKER", reply: reply}
	if strings.Contains(m.View(), "ENDMARKER") {
		t.Fatal("long approval was not scrollable")
	}
	for range 12 {
		m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if !strings.Contains(m.View(), "ENDMARKER") {
		t.Fatal("end of approval is inaccessible")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if <-reply {
		t.Fatal("escape approved")
	}
}
