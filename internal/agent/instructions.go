package agent

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

const maxProjectInstructions = 4096

// projectInstructions reads only the actual root AGENTS.md, not nested files
// or symlink targets. Read it once per turn so resumed sessions see updates.
func projectInstructions(root string) (string, error) {
	if root == "" {
		return "", nil
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	info, err := dir.Lstat("AGENTS.md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("expected a regular file, not a symlink or directory")
	}
	if info.Size() > maxProjectInstructions {
		return "", fmt.Errorf("file exceeds %d bytes", maxProjectInstructions)
	}
	f, err := dir.Open("AGENTS.md")
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return "", errors.New("file changed before it could be read")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxProjectInstructions+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxProjectInstructions {
		return "", fmt.Errorf("file exceeds %d bytes", maxProjectInstructions)
	}
	if !utf8.Valid(b) {
		return "", errors.New("file is not valid UTF-8")
	}
	return strings.TrimSpace(strings.TrimPrefix(string(b), "\uFEFF")), nil
}
