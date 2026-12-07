//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func prepProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// killProcess stops a program: a polite request first, or a hard stop with force.
func killProcess(pid int, force bool) error {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	return syscall.Kill(pid, sig)
}

// platformProcs lists running programs (ps is used when testing off Windows).
func platformProcs() ([]ProcInfo, error) {
	b, err := quietCommand("ps", "-eo", "pid=,rss=,comm=").Output()
	if err != nil {
		return nil, err
	}
	return parsePS(b), nil
}

// localDrives is the whole filesystem off Windows.
func localDrives() []string { return []string{"/"} }

// schedTaskStatus: there are no scheduled tasks to check outside Windows.
func schedTaskStatus(name string) (string, bool) { return "", false }
