package tools

import (
	"context"
	"fmt"
	"testing"

	"kero/internal/provider"
)

func TestCommandOutcomeUsesExitNotOutput(t *testing.T) {
	root := t.TempDir()
	w := new(Workspace)
	for _, c := range []struct {
		mode, command string
		want          CommandOutcome
	}{
		{"plan", "echo should not run", CommandOutcome{State: CommandNotRun}},
		{"ask", "exit 0", CommandOutcome{State: CommandNotRun}},
		{"auto", "echo Error: misleading output", CommandOutcome{State: CommandPassed, HasExitCode: true, ExitCode: 0}},
		{"auto", "exit 7", CommandOutcome{State: CommandFailed, HasExitCode: true, ExitCode: 7}},
	} {
		call := provider.ToolCall{Function: provider.FunctionCall{
			Name: "run_command", Arguments: fmt.Sprintf(`{"command":%q}`, c.command),
		}}
		text, got := w.ExecuteObserved(context.Background(), root, c.mode, call, nil, nil)
		if got != c.want {
			t.Errorf("%s %s => %q and %+v, want %+v", c.mode, c.command, text, got, c.want)
		}
	}
}
