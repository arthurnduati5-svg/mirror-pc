//go:build windows

package main

import "testing"

// Every helper-made command must carry CREATE_NO_WINDOW on Windows.
func TestQuietCommandHidesWindow(t *testing.T) {
	c := quietCommand("whoami")
	if c.SysProcAttr == nil || !c.SysProcAttr.HideWindow || c.SysProcAttr.CreationFlags&0x08000000 == 0 {
		t.Fatalf("window not hidden: %+v", c.SysProcAttr)
	}
}
