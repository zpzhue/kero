// Package worktree provides read-only Git observations for Kero.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var ErrNotRepo = errors.New("Git workspace not detected")

type cappedBuffer struct {
	bytes.Buffer
	limit int
	cut   bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if budget := max(0, b.limit-b.Len()); len(p) > budget {
		b.cut = true
		p = p[:budget]
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}

func command(ctx context.Context, root string, limit int, args ...string) ([]byte, bool, error) {
	argv := append([]string{"--no-pager", "-c", "core.fsmonitor=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	out := cappedBuffer{limit: limit}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, false, err
	}
	return out.Bytes(), out.cut, nil
}

// Paths returns staged, unstaged, untracked, and renamed paths inside the
// requested scope. It never stages anything or modifies the working tree.
func Paths(ctx context.Context, root string) ([]string, error) {
	top, cut, err := command(ctx, root, 16384, "rev-parse", "--show-toplevel")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrNotRepo
	}
	if cut {
		return nil, errors.New("Git workspace path exceeded limit")
	}
	topPath := strings.TrimRight(string(top), "\r\n")
	out, cut, err := command(ctx, root, 512<<10, "status", "--porcelain=v1", "--untracked-files=all", "-z", "--", ".")
	if err != nil {
		return nil, fmt.Errorf("inspect existing workspace changes: %w", err)
	}
	if cut {
		return nil, errors.New("existing changes exceeded protection budget")
	}
	var paths []string
	seen := make(map[string]bool)
	add := func(p string) {
		abs := filepath.Join(topPath, filepath.FromSlash(p))
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		if !seen[abs] {
			seen[abs] = true
			paths = append(paths, abs)
		}
	}
	records := bytes.Split(out, []byte{0})
	for i := 0; i < len(records)-1; i++ {
		entry := records[i]
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, errors.New("unexpected Git status record")
		}
		add(string(entry[3:]))
		if strings.ContainsAny(string(entry[:2]), "RC") {
			i++
			if i >= len(records)-1 {
				return nil, errors.New("incomplete Git rename record")
			}
			add(string(records[i]))
		}
	}
	return paths, nil
}

// Diff displays both versions of tracked changes plus names of untracked
// files. External diff drivers and text converters are never run.
func Diff(ctx context.Context, root string) (string, error) {
	var b strings.Builder
	for _, section := range []struct {
		title string
		extra []string
	}{{"Unstaged", nil}, {"Staged", []string{"--cached"}}} {
		args := append([]string{"diff"}, section.extra...)
		args = append(args, "--no-ext-diff", "--no-textconv", "--no-color", "--", ".")
		out, cut, err := command(ctx, root, 24<<10, args...)
		if err != nil {
			return "", fmt.Errorf("read Git diff: %w", err)
		}
		fmt.Fprintf(&b, "### %s\n", section.title)
		if len(out) == 0 {
			b.WriteString("(none)\n")
		} else {
			b.Write(out)
			b.WriteByte('\n')
		}
		if cut {
			b.WriteString("[diff truncated]\n")
		}
	}
	out, cut, err := command(ctx, root, 8<<10, "ls-files", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return "", fmt.Errorf("list untracked files: %w", err)
	}
	b.WriteString("### Untracked (names only)\n")
	if len(out) == 0 {
		b.WriteString("(none)\n")
	}
	for _, name := range bytes.Split(out, []byte{0}) {
		if len(name) > 0 {
			fmt.Fprintf(&b, "%q\n", name)
		}
	}
	if cut {
		b.WriteString("[names truncated]\n")
	}
	return b.String(), nil
}

// CreateDetached creates an isolated checkout at HEAD. It never stages or
// copies the caller's uncommitted changes. This is not an OS sandbox.
func CreateDetached(ctx context.Context, root, path string) (string, error) {
	return createDetached(ctx, root, path, "HEAD")
}

func createDetached(ctx context.Context, root, path, revision string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("worktree path is required")
	}
	dest, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err = os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("worktree destination must not exist")
	}
	top, cut, err := command(ctx, root, 16384, "rev-parse", "--show-toplevel")
	if err != nil || cut {
		return "", ErrNotRepo
	}
	original := strings.TrimRight(string(top), "\r\n")
	parent, err := filepath.EvalSymlinks(filepath.Dir(dest))
	if err != nil {
		return "", err
	}
	dest = filepath.Join(parent, filepath.Base(dest))
	if rel, err := filepath.Rel(original, dest); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("worktree destination must be outside the original checkout")
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath="+os.DevNull, "worktree", "add", "--detach", "--", dest, revision)
	cmd.Dir = root
	out := cappedBuffer{limit: 8 << 10}
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("create worktree: %w: %s", err, strings.TrimSpace(out.String()))
	}
	return dest, nil
}
