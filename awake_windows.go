//go:build windows

package main

import (
	"runtime"
	"syscall"
	"time"
)

// keepAwake stops Windows from sleeping while a task is active.
func keepAwake(active func() bool, stop <-chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	k := syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")
	const esContinuous, esSystem = 0x80000000, 0x00000001
	on := false
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		want := active()
		if want != on {
			if want {
				k.Call(uintptr(esContinuous | esSystem))
			} else {
				k.Call(uintptr(esContinuous))
			}
			on = want
		}
		select {
		case <-stop:
			k.Call(uintptr(esContinuous))
			return
		case <-t.C:
		}
	}
}
