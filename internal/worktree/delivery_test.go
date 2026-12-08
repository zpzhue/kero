package worktree

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeliveryKeepsParentIndexAndDraftsOutOfPatch(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	parent, _ = filepath.EvalSymlinks(parent)
	git := func(args ...string) []byte {
		cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
		cmd.Dir = parent
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s (%v)", args, b, err)
		}
		return b
	}
	write := func(root, path, body string) {
		if err := os.WriteFile(filepath.Join(root, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	for _, p := range []string{"draft.txt", "staged.txt", "allowed.txt"} {
		write(parent, p, "baseline\n")
	}
	git("add", ".")
	git("commit", "-qm", "base")
	write(parent, "draft.txt", "only in parent\n")
	write(parent, "staged.txt", "staged only in parent\n")
	git("add", "staged.txt")
	write(parent, "scratch.txt", "untracked only in parent\n")
	before := git("status", "--porcelain", "-z")
	if _, err := NewDelivery(ctx, parent, filepath.Join(t.TempDir(), "child"), []string{"staged.txt"}); err == nil {
		t.Fatal("allowed stale staged source")
	}
	d, err := NewDelivery(ctx, parent, filepath.Join(t.TempDir(), "child"), []string{"allowed.txt"})
	if err != nil {
		t.Fatal(err)
	}
	write(d.Root, "allowed.txt", "isolated new content\n")
	s, err := d.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Paths) != 1 || s.Paths[0] != "allowed.txt" || !strings.Contains(string(s.Patch), "+isolated new content") || strings.Contains(string(s.Patch), "only in parent") {
		t.Fatalf("bad task patch: %q", s.Patch)
	}
	if !bytes.Equal(before, git("status", "--porcelain", "-z")) {
		t.Fatal("parent changed")
	}
	write(d.Root, "extra.txt", "not authorized\n")
	if _, err := d.Snapshot(ctx); err == nil {
		t.Fatal("included untracked out-of-scope change")
	}
}
