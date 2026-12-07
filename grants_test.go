package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRememberedYes(t *testing.T) {
	a, work, _, other := newTestApp(t)
	_ = work
	claude := "Claude · test-app"
	chatgpt := "ChatGPT · test-app"

	// first job on a folder outside Work asks
	t1, ap := a.store.NewTask("look around", []string{other}, false, 30, claude)
	if t1.State != "pending" || ap == nil {
		t.Fatalf("first job must ask, got %s", t1.State)
	}
	if !strings.Contains(ap.Detail, "also covers these folders for this AI for 60 min") {
		t.Fatalf("the box must say the Yes is remembered: %s", ap.Detail)
	}
	if err := a.store.Decide(ap.ID, "", true, true); err != nil {
		t.Fatal(err)
	}

	// same AI, same folder: no new box
	t2, ap2 := a.store.NewTask("again", []string{other}, false, 30, claude)
	if t2.State != "active" || ap2 != nil || !strings.Contains(t2.Reason, "earlier Yes") {
		t.Fatalf("remembered Yes should cover it: %+v", t2)
	}
	// a folder inside it is covered too
	sub := filepath.Join(other, "deeper")
	if t3, _ := a.store.NewTask("sub", []string{sub}, false, 30, claude); t3.State != "active" {
		t.Fatalf("subfolder must be covered, got %s", t3.State)
	}
	// but not another AI, another folder, or more access than was granted
	if t4, _ := a.store.NewTask("other ai", []string{other}, false, 30, chatgpt); t4.State != "pending" {
		t.Fatalf("a different AI must ask, got %s", t4.State)
	}
	if t5, _ := a.store.NewTask("elsewhere", []string{filepath.Join(filepath.Dir(other), "other2")}, false, 30, claude); t5.State != "pending" {
		t.Fatalf("another folder must ask, got %s", t5.State)
	}
	if t6, _ := a.store.NewTask("write", []string{other}, true, 30, claude); t6.State != "pending" {
		t.Fatalf("write access was not granted by a read-only Yes, got %s", t6.State)
	}
	// the dashboard can list and forget remembered answers
	if g := a.store.Grants(); len(g) != 1 {
		t.Fatalf("grants: %v", g)
	}
	code, _ := adminDo(t, a, "POST", "/admin/grants/forget", "{}")
	if code != 200 {
		t.Fatal("forget failed")
	}
	if t7, _ := a.store.NewTask("after forget", []string{other}, false, 30, claude); t7.State != "pending" {
		t.Fatalf("after forgetting it must ask, got %s", t7.State)
	}
}

func TestRememberedYesLimits(t *testing.T) {
	a, _, prod, other := newTestApp(t)
	claude := "Claude · x"
	grant := func(paths []string, write bool) {
		a.store.ForgetGrants("")
		tk, ap := a.store.NewTask("g", paths, write, 30, claude)
		if tk.State != "pending" || ap == nil {
			t.Fatalf("setup: %s", tk.State)
		}
		_ = a.store.Decide(ap.ID, "", true, true)
	}
	// production folders always ask, every time
	grant([]string{prod}, true)
	if tk, _ := a.store.NewTask("prod again", []string{prod}, true, 30, claude); tk.State != "pending" {
		t.Fatalf("production must ask every time, got %s", tk.State)
	}
	// Ask-every-time mode never remembers
	grant([]string{other}, false)
	_ = a.updateConfig(func(c *Config) { c.Mode = "cautious" })
	if tk, _ := a.store.NewTask("cautious", []string{other}, false, 30, claude); tk.State != "pending" {
		t.Fatalf("cautious mode must ask every time, got %s", tk.State)
	}
	_ = a.updateConfig(func(c *Config) { c.Mode = "balanced" })
	// turning it off
	_ = a.updateConfig(func(c *Config) { z := 0; c.RememberMin = &z })
	if tk, _ := a.store.NewTask("off", []string{other}, false, 30, claude); tk.State != "pending" {
		t.Fatalf("with remembering off it must ask, got %s", tk.State)
	}
	// expiry
	_ = a.updateConfig(func(c *Config) { c.RememberMin = nil })
	grant([]string{other}, false)
	a.store.mu.Lock()
	for i := range a.store.grants {
		a.store.grants[i].Until = time.Now().Add(-time.Second)
	}
	a.store.mu.Unlock()
	if tk, _ := a.store.NewTask("expired", []string{other}, false, 30, claude); tk.State != "pending" {
		t.Fatalf("an expired Yes must ask again, got %s", tk.State)
	}
	// pausing forgets
	grant([]string{other}, false)
	a.store.SetPaused(true)
	a.store.SetPaused(false)
	if tk, _ := a.store.NewTask("paused", []string{other}, false, 30, claude); tk.State != "pending" {
		t.Fatalf("pause must forget remembered answers, got %s", tk.State)
	}
}

func TestWholePCYesIsNeverRemembered(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	tk, ap := a.store.newTask("pc", pcRoots(), false, 30, "Claude · x", true)
	if tk.State != "pending" || ap == nil {
		t.Fatalf("whole-PC must ask: %s", tk.State)
	}
	_ = a.store.Decide(ap.ID, "", true, true)
	if len(a.store.Grants()) != 0 {
		t.Fatal("a whole-PC Yes must never be remembered")
	}
}

func TestRememberSettingNeedsBoxToIncrease(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.c.Hardened = true
	z := 0
	_ = a.updateConfig(func(c *Config) { c.RememberMin = &z })
	code, m := adminDo(t, a, "POST", "/admin/settings", `{"remember_minutes":240}`)
	if code != 202 || m["needs_confirmation"] != true {
		t.Fatalf("remembering longer gives the AI more, so it needs the PC box: %d %v", code, m)
	}
	// shorter is instant
	four := 240
	_ = a.updateConfig(func(c *Config) { c.RememberMin = &four })
	code, _ = adminDo(t, a, "POST", "/admin/settings", `{"remember_minutes":15}`)
	if code != 200 || a.cfg().rememberMinutes() != 15 {
		t.Fatalf("shorter must apply at once: %d %d", code, a.cfg().rememberMinutes())
	}
}
