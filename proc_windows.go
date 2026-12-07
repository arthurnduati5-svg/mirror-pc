//go:build windows

package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func prepProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	k := quietCommand("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	_ = k.Run()
}

// killProcess closes a program (and what it started). Without force it asks politely first, like closing the window.
func killProcess(pid int, force bool) error {
	args := []string{"/T", "/PID", strconv.Itoa(pid)}
	if force {
		args = append([]string{"/F"}, args...)
	}
	k := quietCommand("taskkill", args...)
	if out, err := k.CombinedOutput(); err != nil {
		if !force && strings.Contains(strings.ToLower(string(out)), "forcefully") {
			return errNeedForce
		}
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

var (
	k32              = syscall.NewLazyDLL("kernel32.dll")
	getProcMem       = k32.NewProc("K32GetProcessMemoryInfo")
	getLogicalDrives = k32.NewProc("GetLogicalDrives")
	getDriveType     = k32.NewProc("GetDriveTypeW")
)

// localDrives lists the PC's own drives (fixed and USB). It never touches network drives, which can hang.
func localDrives() []string {
	mask, _, _ := getLogicalDrives.Call()
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, err := syscall.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		if t, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(p))); t == 2 || t == 3 { // removable, fixed
			out = append(out, root)
		}
	}
	if len(out) == 0 {
		out = []string{`C:\`}
	}
	return out
}

type procMemCounters struct {
	cb, pageFaults                                                                               uint32
	peakWS, workingSet, qpPeakPaged, qpPaged, qpPeakNonPaged, qpNonPaged, pagefile, peakPagefile uintptr
}

// platformProcs lists running programs through the Windows process snapshot: instant, unlike tasklist,
// which took half a minute on some PCs.
func platformProcs() ([]ProcInfo, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return tasklistProcs()
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := syscall.Process32First(snap, &pe); err != nil {
		return tasklistProcs()
	}
	var out []ProcInfo
	for {
		p := ProcInfo{PID: int(pe.ProcessID), Name: syscall.UTF16ToString(pe.ExeFile[:])}
		if h, err := syscall.OpenProcess(0x1000, false, pe.ProcessID); err == nil { // PROCESS_QUERY_LIMITED_INFORMATION
			var m procMemCounters
			m.cb = uint32(unsafe.Sizeof(m))
			if r, _, _ := getProcMem.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); r != 0 {
				p.MemMB = int(m.workingSet >> 20)
			}
			_ = syscall.CloseHandle(h)
		}
		out = append(out, p)
		if err := syscall.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return out, nil
}

func tasklistProcs() ([]ProcInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := quietCommandContext(ctx, "tasklist", "/FO", "CSV", "/NH")
	b, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parseTasklist(b), nil
}

// schedTaskStatus asks Task Scheduler about one task: its state ("Running", "Ready", "Disabled") and whether it exists.
func schedTaskStatus(name string) (string, bool) {
	out, err := quietCommand("schtasks", "/Query", "/TN", name, "/FO", "CSV", "/NH").Output()
	if err != nil {
		return "", false
	}
	return parseSchtasksStatus(string(out)), true
}
