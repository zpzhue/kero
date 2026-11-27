//go:build !windows

package tools

import (
	"os/exec"
	"syscall"
)

type processTree struct{}

func prepareProcess(cmd *exec.Cmd) (*processTree, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &processTree{}, nil
}

func (*processTree) started(*exec.Cmd) error { return nil }
func (*processTree) kill(cmd *exec.Cmd) error {
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err == syscall.ESRCH { return nil }
	return err
}
func (*processTree) close() {}
