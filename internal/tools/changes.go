package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kero/internal/worktree"
)

// TrackChanges observes only completed native replacements, never shell actions.
func (w *Workspace) TrackChanges(observe func(worktree.Change)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.changeObserver = observe
}
func (w *Workspace) observeChange(label string, before, after []byte) {
	if w != nil && w.changeObserver != nil {
		w.changeObserver(worktree.Change{Path: filepath.ToSlash(label), Before: string(before), After: string(after)})
	}
}

func DiffChanges(changes []worktree.Change) string {
	var out strings.Builder
	for _, c := range changes {
		fmt.Fprintf(&out, "--- %s\n+++ %s\n%s", c.Path, c.Path, diffLines(c.Before, c.After))
	}
	return out.String()
}

// ApplyChanges checks the entire set before writing, then rechecks each file
// before its atomic replacement. It deliberately does not stage or merge.
func ApplyChanges(ctx context.Context, root string, changes []worktree.Change, undo bool) ([]worktree.Change, error) {
	if len(changes) == 0 {
		return nil, errors.New("no recorded replacements")
	}
	if len(changes) > 64 {
		return nil, errors.New("too many replacements")
	}
	var err error
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	fsroot, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer fsroot.Close()
	// Confirm this is a Git checkout even on undo; fail closed if it cannot be inspected.
	dirty, err := worktree.Paths(ctx, root)
	if err != nil {
		return nil, err
	}
	if undo {
		dirty, err = worktree.StagedPaths(ctx, root)
		if err != nil {
			return nil, err
		}
	}
	blocked := map[string]bool{}
	for _, p := range dirty {
		blocked[protectionKey(p)] = true
	}
	type target struct {
		change worktree.Change
		path   string
		before fileSnapshot
	}
	var plan []target
	seen := map[string]bool{}
	bytes := 0
	for _, c := range changes {
		bytes += len(c.Before) + len(c.After)
		if bytes > worktree.MaxReviewBytes {
			return nil, errors.New("review exceeds byte limit")
		}
		if _, err := worktree.DeliveryPath(c.Path); err != nil {
			return nil, err
		}
		path := filepath.Join(root, filepath.FromSlash(c.Path))
		resolved, err := workspacePath(root, c.Path)
		if err != nil || resolved != path || seen[protectionKey(path)] || blocked[protectionKey(path)] {
			return nil, fmt.Errorf("conflict on %q; no changes applied", c.Path)
		}
		for _, p := range dirty {
			if strings.HasPrefix(protectionKey(path), protectionKey(p)+string(filepath.Separator)) {
				return nil, fmt.Errorf("conflict on %q; no changes applied", c.Path)
			}
		}
		if undo {
			c.Before, c.After = c.After, c.Before
		}
		data, info, err := readFile(fsroot, root, path)
		if err != nil {
			return nil, fmt.Errorf("cannot verify %q; no changes applied", c.Path)
		}
		if !undo {
			c = withCheckoutLineEndings(c, string(data))
		}
		if string(data) != c.Before {
			return nil, fmt.Errorf("content changed in %q; no changes applied", c.Path)
		}
		if c.Before == c.After {
			continue
		}
		seen[protectionKey(path)] = true
		plan = append(plan, target{change: c, path: path, before: snapshot(data, info)})
	}
	var applied []worktree.Change
	for _, t := range plan {
		rel := filepath.FromSlash(t.change.Path)
		if _, err := replaceFile(ctx, fsroot, root, t.path, rel, t.before, []byte(t.change.After)); err != nil {
			return applied, fmt.Errorf("stopped at %q after %d replacement(s): %w", t.change.Path, len(applied), err)
		}
		applied = append(applied, t.change)
	}
	return applied, nil
}

// Compare only the LF/CRLF representation of a clean checked-out file. Git
// stores text canonically even when a checkout uses CRLF. Record the exact
// bytes we actually replaced so undo never normalizes a later user edit.
func withCheckoutLineEndings(c worktree.Change, current string) worktree.Change {
	currentKind := newlineKinds([]byte(current))
	beforeKind := newlineKinds([]byte(c.Before))
	afterKind := newlineKinds([]byte(c.After))
	if currentKind != 1 && currentKind != 2 {
		return c
	}
	if beforeKind > 2 || afterKind > 2 {
		return c
	}
	logical := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if logical(current) != logical(c.Before) {
		return c
	}
	c.Before = current
	c.After = logical(c.After)
	if currentKind == 2 {
		c.After = strings.ReplaceAll(c.After, "\n", "\r\n")
	}
	return c
}
