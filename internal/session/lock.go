package session

import (
	"os"
	"path/filepath"
)

// Use an OS advisory lock, not a port derived from the session ID. The sidecar
// remains after Close; deleting it would let another process lock a new inode.
func lockSession(sessionPath string) (*os.File, error) {
	dir := filepath.Join(filepath.Dir(filepath.Dir(sessionPath)), "session-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, filepath.Base(sessionPath)+".lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
