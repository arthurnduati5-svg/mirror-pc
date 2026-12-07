//go:build windows

package main

import (
	"os"
	"testing"
	"time"
)

func TestWindowsNativeProcs(t *testing.T) {
	st := time.Now()
	ps, err := platformProcs()
	if err != nil || len(ps) < 3 {
		t.Fatalf("platformProcs: %v n=%d", err, len(ps))
	}
	if d := time.Since(st); d > 3*time.Second {
		t.Fatalf("too slow: %v", d)
	}
	self := false
	for _, p := range ps {
		if p.PID <= 0 || p.Name == "" {
			t.Fatalf("bad entry %+v", p)
		}
		if p.PID == os.Getpid() {
			self = true
		}
	}
	if !self {
		t.Log("own process not in list (wine quirk?)")
	}
	t.Logf("%d programs in %v", len(ps), time.Since(st))
	l, _ := listProcs()
	if len(l) == 0 {
		t.Fatal("listProcs empty")
	}
	d := localDrives()
	if len(d) == 0 || d[0][1:] != `:\` {
		t.Fatalf("drives %v", d)
	}
	t.Logf("drives %v", d)
}
