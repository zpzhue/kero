package tools

import (
	"fmt"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

type processTree struct { job windows.Handle }

func prepareProcess(cmd *exec.Cmd) (*processTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil { return nil, err }
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	return &processTree{job: job}, nil
}

func (p *processTree) started(cmd *exec.Cmd) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(cmd.Process.Pid))
	if err != nil { return err }
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(p.job, h); err != nil { return err }
	status, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(h))
	if status != 0 { return fmt.Errorf("resume process: NTSTATUS %#x", status) }
	return nil
}

func (p *processTree) kill(*exec.Cmd) error { return windows.TerminateJobObject(p.job, 1) }
func (p *processTree) close() { _ = windows.CloseHandle(p.job) }
