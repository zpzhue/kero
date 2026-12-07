package tools

import "fmt"

type CommandState string

const (
	CommandNotRun   CommandState = "not run"
	CommandPassed   CommandState = "passed"
	CommandFailed   CommandState = "failed"
	CommandCanceled CommandState = "canceled"
)

// CommandOutcome comes from the executor, not the command's printed output.
type CommandOutcome struct {
	State       CommandState
	HasExitCode bool
	ExitCode    int
}

func (r CommandOutcome) Label() string {
	if r.HasExitCode {
		return fmt.Sprintf("%s (exit %d)", r.State, r.ExitCode)
	}
	return string(r.State)
}
