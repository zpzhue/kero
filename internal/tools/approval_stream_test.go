package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"kero/internal/provider"
)

func TestLargeEditApprovalIsCompleteAndDenialDoesNotWrite(t *testing.T) {
	root := t.TempDir()
	content := strings.Repeat("a", maxOutput+100) + "END-MARKER"
	args, _ := json.Marshal(map[string]string{"path":"new.txt", "old":"", "new":content})
	call := provider.ToolCall{Function:provider.FunctionCall{Name:"edit_file", Arguments:string(args)}}
	var prompt string
	result := Execute(context.Background(), root, "ask", call, func(s string) bool { prompt=s; return false })
	if !strings.Contains(prompt, "END-MARKER") || !strings.Contains(result, "denied") { t.Fatalf("incomplete approval or denial: %s", result) }
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) { t.Fatalf("denial changed file: %v", err) }
}

func TestCommandStreamsBeforeCancellation(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, "leaked.txt")
	var command string
	if runtime.GOOS == "windows" {
		command = `powershell -NoProfile -Command "[Console]::Write('READY'); Start-Sleep -Seconds 2; Set-Content -Path '` + strings.ReplaceAll(marker, "'", "''") + `' -Value leaked"`
	} else {
		// Readiness and the marker both come from the background subshell, so a
		// descendant that escapes cancellation leaks the marker itself.
		command = "( printf READY; sleep 2; printf leaked > '" + strings.ReplaceAll(marker, "'", `'\''`) + "' ) & wait"
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 8)
	done := make(chan string, 1)
	go func() { done <- commandRunForTest(ctx, root, command, func(s string) { got <- s }) }()
	select {
	case text := <-got:
		if !strings.Contains(text, "READY") { t.Fatalf("unexpected output: %q", text) }
	case <-time.After(5*time.Second): t.Fatal("no live output")
	}
	cancel()
	select {
	case result := <-done:
		if !strings.Contains(result, "context canceled") || strings.Contains(result, "cleanup failed") { t.Fatalf("unexpected cancellation result: %s", result) }
	case <-time.After(5*time.Second): t.Fatal("cancel did not terminate command")
	}
	time.Sleep(2500*time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) { t.Fatalf("child process survived cancellation: %v", err) }
}

func commandRunForTest(ctx context.Context, root, text string, output func(string)) string {
	return command(ctx, root, text, output)
}
