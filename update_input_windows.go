//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	procLastInputInfo = syscall.NewLazyDLL("user32.dll").NewProc("GetLastInputInfo")
	procTickCount     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetTickCount")
)

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

// inputIdleFor says how long it is since the last key press or mouse move in this session.
// ok is false when Windows cannot tell, and then the caller treats the PC as not in use.
func inputIdleFor() (time.Duration, bool) {
	li := lastInputInfo{cbSize: uint32(unsafe.Sizeof(lastInputInfo{}))}
	if r, _, _ := procLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return 0, false
	}
	now, _, _ := procTickCount.Call()
	return time.Duration(uint32(now)-li.dwTime) * time.Millisecond, true
}
