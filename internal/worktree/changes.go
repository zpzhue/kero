package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxReviewBytes = 128 << 10

// Change is a bounded, observed replacement of an existing regular text file.
type Change struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type reviewedDelivery struct {
	Delivery
	Parent string
	Digest string
}

func (d Delivery) SaveReview(ctx context.Context, parent string, snapshot Snapshot) error {
	p, err := absoluteRoot(parent)
	if err != nil {
		return err
	}
	path, err := reviewFile(ctx, d.Root)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(snapshot.Patch)
	data, err := json.Marshal(reviewedDelivery{Delivery: d, Parent: p, Digest: hex.EncodeToString(sum[:])})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func absoluteRoot(path string) (string, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

func reviewFile(ctx context.Context, root string) (string, error) {
	b, cut, err := command(ctx, root, 16384, "rev-parse", "--absolute-git-dir")
	if err != nil || cut {
		return "", errors.New("could not identify the delegated Git worktree")
	}
	return filepath.Join(strings.TrimRight(string(b), "\r\n"), "kero-delivery.json"), nil
}

func ReviewedChanges(ctx context.Context, parent, child string) ([]Change, []byte, error) {
	p, err := absoluteRoot(parent)
	if err != nil {
		return nil, nil, err
	}
	c, err := absoluteRoot(child)
	if err != nil {
		return nil, nil, err
	}
	if p == c {
		return nil, nil, errors.New("source checkout must be separate")
	}
	f, err := reviewFile(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	stat, err := os.Lstat(f)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > MaxReviewBytes {
		return nil, nil, errors.New("no bounded Kero review record in that worktree")
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return nil, nil, err
	}
	var r reviewedDelivery
	if json.Unmarshal(b, &r) != nil || r.Parent != p || r.Root != c {
		return nil, nil, errors.New("review record does not belong to these worktrees")
	}
	snap, err := r.Snapshot(ctx)
	if err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256(snap.Patch)
	if r.Digest != hex.EncodeToString(sum[:]) {
		return nil, nil, errors.New("delegated worktree changed after review; no changes applied")
	}
	if bytes.Contains(snap.Patch, []byte("\nold mode ")) || bytes.Contains(snap.Patch, []byte("\nnew mode ")) {
		return nil, nil, errors.New("mode changes are not eligible for text transfer")
	}
	if len(snap.Paths) == 0 {
		return nil, nil, errors.New("no reviewed changes to apply")
	}
	var changes []Change
	total := 0
	for _, name := range snap.Paths {
		if _, err := DeliveryPath(name); err != nil {
			return nil, nil, err
		}
		before, cut, err := command(ctx, c, MaxReviewBytes, "show", r.Base+":"+name)
		if err != nil || cut {
			return nil, nil, errors.New("could not read bounded baseline file")
		}
		path := filepath.Join(c, filepath.FromSlash(name))
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return nil, nil, errors.New("delegated file was moved or replaced")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxReviewBytes {
			return nil, nil, errors.New("delegated file is not an eligible text file")
		}
		after, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		total += len(before) + len(after)
		if total > MaxReviewBytes || !utf8.Valid(before) || !utf8.Valid(after) || bytes.IndexByte(before, 0) >= 0 || bytes.IndexByte(after, 0) >= 0 {
			return nil, nil, errors.New("reviewed changes exceed the text transfer limit")
		}
		if bytes.Equal(before, after) {
			return nil, nil, fmt.Errorf("mode-only change not supported for %q", name)
		}
		changes = append(changes, Change{Path: name, Before: string(before), After: string(after)})
	}
	// Re-read the diff after collecting the content to reject a moved review.
	again, err := r.Snapshot(ctx)
	if err != nil || !bytes.Equal(snap.Patch, again.Patch) {
		return nil, nil, errors.New("delegated worktree changed during review")
	}
	return changes, snap.Patch, nil
}

// StagedPaths reports paths with existing changes to the Git index. Unlike
// Paths this does not include Kero's own unstaged edits.
func StagedPaths(ctx context.Context, root string) ([]string, error) {
	b, cut, err := command(ctx, root, 512<<10, "diff", "--cached", "--relative", "--no-renames", "--name-only", "-z", "--")
	if err != nil || cut {
		return nil, errors.New("could not verify staged paths")
	}
	var out []string
	for _, part := range bytes.Split(b, []byte{0}) {
		if len(part) > 0 {
			out = append(out, filepath.Join(root, filepath.FromSlash(string(part))))
		}
	}
	return out, nil
}
