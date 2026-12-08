package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/terminal"
	"kero/internal/tools"
	"kero/internal/worktree"
)

func runChanges(ctx context.Context, args []string, root string, out io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: kero changes review|apply <child-worktree>; kero changes task|undo <session-id>")
	}
	op, arg := args[0], args[1]
	if op == "apply" || op == "undo" {
		c, err := config.LoadForWorkspace(root)
		if errors.Is(err, os.ErrNotExist) {
			c, err = (config.Config{}).ForWorkspace(root)
		}
		if err != nil {
			return err
		}
		if err == nil && c.Permission == "plan" {
			return errors.New("leave Plan mode before applying or undoing changes")
		}
	}
	switch op {
	case "review", "apply":
		changes, patch, err := worktree.ReviewedChanges(ctx, root, arg)
		if err != nil {
			return err
		}
		if op == "review" {
			fmt.Fprint(out, terminal.Safe(string(patch)))
			return nil
		}
		return applyReviewedTask(ctx, root, changes, out)
	case "task", "undo":
		if strings.TrimSpace(arg) == "" {
			return errors.New("a session ID is required")
		}
		s, _, err := session.Open(arg, root)
		if err != nil {
			return err
		}
		defer s.Close()
		task := s.Task()
		if len(task.Changes) == 0 {
			return errors.New("no recorded existing-file replacements in the latest task")
		}
		if op == "task" {
			if task.ChangesIncomplete {
				fmt.Fprintln(out, "Partial record: some replacements could not be recorded.")
			}
			fmt.Fprint(out, terminal.Safe(tools.DiffChanges(task.Changes)))
			return nil
		}
		applied, err := agent.UndoTaskChanges(ctx, root, s)
		fmt.Fprintf(out, "Reverted %d recorded replacement(s); index unchanged.\n", applied)
		return err
	default:
		return errors.New("unknown changes operation; use review, apply, task, or undo")
	}
}

func applyReviewedTask(ctx context.Context, root string, changes []worktree.Change, out io.Writer) error {
	s, _, err := session.Open("", root)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.AppendMessage(provider.Message{Role: "user", Content: "Apply an isolated, reviewed child task"}); err != nil {
		return err
	}
	task, err := session.NewTask("Apply an isolated, reviewed child task")
	if err != nil {
		return err
	}
	task.Status = "interrupted"
	// Persist the in-progress receipt before writes; a crash never marks it undoable.
	task.ChangesIncomplete = true
	if err = s.SaveTask(task); err != nil {
		return err
	}
	applied, runErr := tools.ApplyChanges(ctx, root, changes, false)
	task.Changes = applied
	task.ChangesIncomplete = false
	if runErr == nil {
		task.Status = "finished"
	}
	saveErr := s.SaveTask(task)
	fmt.Fprintf(out, "Applied %d reviewed replacement(s); index unchanged. Undo session: %s\n", len(applied), s.ID())
	return errors.Join(runErr, saveErr)
}
