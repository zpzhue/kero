package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Delivery is an isolated checkout for one narrowly scoped writing task.
// It never imports files from the parent's working tree or applies a patch back.
type Delivery struct {
	Root  string
	Base  string
	Files []string
}

type Snapshot struct {
	Paths []string
	Patch []byte
}

func NewDelivery(ctx context.Context, parent, dest string, files []string) (Delivery, error) {
	var d Delivery
	if len(files) == 0 || len(files) > 8 {
		return d, errors.New("choose 1–8 exact tracked paths")
	}
	parent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return d, err
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return d, err
	}
	top, cut, err := command(ctx, parent, 16384, "rev-parse", "--show-toplevel")
	if err != nil || cut || filepath.Clean(strings.TrimSpace(string(top))) != parent {
		return d, errors.New("run delegated writes from the Git repository root")
	}
	rev, cut, err := command(ctx, parent, 128, "rev-parse", "--verify", "HEAD")
	if err != nil || cut {
		return d, errors.New("could not pin the current Git HEAD")
	}
	d.Base = strings.TrimSpace(string(rev))
	dirty, err := Paths(ctx, parent)
	if err != nil {
		return d, err
	}
	for _, name := range files {
		c, err := DeliveryPath(name)
		if err != nil {
			return d, err
		}
		if slices.Contains(d.Files, c) {
			return d, fmt.Errorf("duplicate delegated path: %q", c)
		}
		absolute := filepath.Join(parent, filepath.FromSlash(c))
		for _, p := range dirty {
			if p == absolute || strings.HasPrefix(absolute, p+string(filepath.Separator)) {
				return d, fmt.Errorf("delegated path %q has an existing change; commit it or choose a clean path", c)
			}
		}
		got, cut, err := command(ctx, parent, 16384, "--literal-pathspecs", "ls-tree", "-z", d.Base, "--", c)
		fields := strings.SplitN(string(got), "\t", 2)
		if err != nil || cut || len(fields) != 2 || fields[1] != c+"\x00" || (!strings.HasPrefix(fields[0], "100644 blob ") && !strings.HasPrefix(fields[0], "100755 blob ")) {
			return d, fmt.Errorf("delegated path %q must be a regular tracked file at HEAD", c)
		}
		d.Files = append(d.Files, c)
	}
	slices.Sort(d.Files)
	d.Root, err = createDetached(ctx, parent, dest, d.Base)
	return d, err
}

// DeliveryPath accepts only exact, non-hidden, slash-separated relative files.
func DeliveryPath(path string) (string, error) {
	if path == "" || strings.ContainsAny(path, "\\:\r\n\x00") || filepath.IsAbs(path) || filepath.VolumeName(path) != "" {
		return "", fmt.Errorf("invalid delegated path %q", path)
	}
	for _, p := range strings.Split(path, "/") {
		if p == "" || strings.HasPrefix(p, ".") {
			return "", fmt.Errorf("invalid delegated path %q", path)
		}
	}
	return path, nil
}

// Snapshot takes a bounded, review-only diff from the pinned base. A path
// outside the grant (including newly created entries) prevents handoff.
func (d Delivery) Snapshot(ctx context.Context) (Snapshot, error) {
	var s Snapshot
	head, cut, err := command(ctx, d.Root, 128, "rev-parse", "--verify", "HEAD")
	if err != nil || cut || strings.TrimSpace(string(head)) != d.Base {
		return s, errors.New("delegated worktree no longer has its pinned base")
	}
	paths, err := Paths(ctx, d.Root)
	if err != nil {
		return s, err
	}
	for _, abs := range paths {
		rel, err := filepath.Rel(d.Root, abs)
		if err != nil || !slices.Contains(d.Files, filepath.ToSlash(rel)) {
			return s, errors.New("delegated workspace has an out-of-scope change; inspect it manually")
		}
		info, err := os.Lstat(abs)
		if err != nil || !info.Mode().IsRegular() {
			return s, errors.New("delegated workspace no longer contains a regular allowed file")
		}
		s.Paths = append(s.Paths, filepath.ToSlash(rel))
	}
	slices.Sort(s.Paths)
	patch, cut, err := command(ctx, d.Root, 256<<10, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--binary", d.Base, "--")
	if err != nil || cut {
		return s, errors.New("could not produce a bounded task patch; inspect the isolated workspace manually")
	}
	s.Patch = patch
	return s, nil
}
