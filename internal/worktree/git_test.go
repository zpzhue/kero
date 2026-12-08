package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func gitTest(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, data)
	}
	return string(data)
}

func TestDiffProtectionAndWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	root, _ = filepath.EvalSymlinks(root)
	gitTest(t, root, "init", "-q")
	gitTest(t, root, "config", "user.name", "Kero test")
	gitTest(t, root, "config", "user.email", "kero@example.invalid")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("tracked.txt", "committed\n")
	gitTest(t, root, "add", "tracked.txt")
	gitTest(t, root, "commit", "-qm", "fixture")
	write("tracked.txt", "staged content\n")
	gitTest(t, root, "add", "tracked.txt")
	write("tracked.txt", "worktree content\n")
	write("notes.txt", "private untracked content\n")
	status := gitTest(t, root, "status", "--porcelain")
	ctx := context.Background()
	diff, err := Diff(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{"### Staged", "### Unstaged", "+worktree content", "+staged content", "notes.txt"} {
		if !strings.Contains(diff, wanted) {
			t.Fatalf("missing %q: %s", wanted, diff)
		}
	}
	if strings.Contains(diff, "private untracked content") {
		t.Fatal("read untracked contents")
	}
	paths, err := Paths(ctx, root)
	if err != nil || !slices.Contains(paths, filepath.Join(root, "tracked.txt")) || !slices.Contains(paths, filepath.Join(root, "notes.txt")) {
		t.Fatalf("paths=%v err=%v", paths, err)
	}
	isolated, err := CreateDetached(ctx, root, filepath.Join(parent, "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(isolated, "tracked.txt"))
	if err != nil || string(data) != "committed\n" && string(data) != "committed\r\n" {
		t.Fatalf("isolated contents: %q (%v)", data, err)
	}
	if gitTest(t, root, "status", "--porcelain") != status {
		t.Fatal("original workspace or index changed")
	}
}
