package tools

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

type processTree struct{ job windows.Handle }

func prepareProcess(cmd *exec.Cmd) (*processTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	// cmd.exe parses /C itself; Go's standard argument quoting uses backslashes,
	// which cmd.exe does not treat as quote escapes. /S removes only the outer
	// wrapper, leaving the supplied command for cmd.exe to interpret verbatim.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if strings.EqualFold(filepath.Base(cmd.Path), "cmd.exe") && len(cmd.Args) == 3 && strings.EqualFold(cmd.Args[1], "/C") {
		cmd.SysProcAttr.CmdLine = syscall.EscapeArg(cmd.Path) + ` /S /C "` + cmd.Args[2] + `"`
	}
	return &processTree{job: job}, nil
}

func (p *processTree) started(cmd *exec.Cmd) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(p.job, h); err != nil {
		return err
	}
	status, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(h))
	if status != 0 {
		return fmt.Errorf("resume process: NTSTATUS %#x", status)
	}
	return nil
}

func (p *processTree) kill(*exec.Cmd) error { return windows.TerminateJobObject(p.job, 1) }
func (p *processTree) close()               { _ = windows.CloseHandle(p.job) }
