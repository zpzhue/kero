package terminal

// Interactive reports whether stdin and stdout are an interactive terminal.
func Interactive() bool { return interactiveTerminal() }
