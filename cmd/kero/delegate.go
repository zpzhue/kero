package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"
	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/terminal"
)

// The explicit CLI invocation grants this one isolated task, not future turns.
func runDelegate(parent context.Context, args []string, root string, out io.Writer) error {
	f := pflag.NewFlagSet("kero delegate", pflag.ContinueOnError)
	f.SetOutput(out)
	dest := f.String("worktree", "", "New checkout directory outside the parent repository")
	allow := f.StringArray("allow", nil, "Exact existing file to allow (repeatable)")
	name := f.String("profile", "", "Configured model profile")
	f.Usage = func() {
		fmt.Fprintln(out, `Usage: kero delegate --worktree <new-path> --allow <file> [--allow <file>] "task"`)
		f.PrintDefaults()
	}
	if err := f.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 1 || strings.TrimSpace(f.Arg(0)) == "" || *dest == "" || len(*allow) == 0 {
		return errors.New("delegate requires a new worktree, exact --allow files, and one quoted task")
	}
	c, err := config.LoadForWorkspace(root)
	if err != nil {
		return err
	}
	if c.Permission == "plan" {
		return errors.New("writing delegation is disabled while the saved permission mode is Plan")
	}
	chosen, err := c.RouteProfile(f.Arg(0), *name)
	if err != nil {
		return err
	}
	client, err := agent.Client(chosen.Profile)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(*dest)
	if err != nil {
		return err
	}
	r := agent.Runner{Client: client, Window: 32768}
	report, err := r.DelegateWrite(parent, root, agent.WriteDelegation{Destination: target, Files: *allow, Goal: f.Arg(0)})
	if report != "" {
		fmt.Fprint(out, terminal.Safe(report))
	}
	return err
}
