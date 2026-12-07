//go:build windows

package main

import (
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	mbYesNo         = 0x00000004
	mbIconWarning   = 0x00000030
	mbDefButton2    = 0x00000100
	mbSystemModal   = 0x00001000
	mbSetForeground = 0x00010000
	mbTopmost       = 0x00040000
)

// osConfirm shows a Yes/No box on the user's desktop and returns 6 (yes), 7 (no) or something else (timeout/closed).
// The box belongs to the elevated Guardian, so programs running with normal rights cannot click it (UIPI).
func osConfirm(title, text string, timeout time.Duration) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t, err1 := syscall.UTF16PtrFromString(text)
	c, err2 := syscall.UTF16PtrFromString(title)
	if err1 != nil || err2 != nil {
		return -1
	}
	flags := uintptr(mbYesNo | mbIconWarning | mbDefButton2 | mbSystemModal | mbSetForeground | mbTopmost)
	user32 := syscall.NewLazyDLL("user32.dll")
	if p := user32.NewProc("MessageBoxTimeoutW"); p.Find() == nil {
		r, _, _ := p.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags, 0, uintptr(timeout.Milliseconds()))
		return int(r)
	}
	r, _, _ := user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	return int(r)
}
