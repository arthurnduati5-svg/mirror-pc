package main

import (
	"strings"
	"testing"
)

func TestParseSchtasksStatus(t *testing.T) {
	if g := parseSchtasksStatus("\"MirrorStandard\",\"N/A\",\"Ready\"\r\n"); g != "Ready" {
		t.Fatalf("got %q", g)
	}
	if g := parseSchtasksStatus("\"\\MirrorWorker\",\"12/8/2026 9:00:00 AM\",\"Disabled\""); g != "Disabled" {
		t.Fatalf("got %q", g)
	}
	if g := parseSchtasksStatus(""); g != "" {
		t.Fatalf("empty: %q", g)
	}
}

func TestStartupProblems(t *testing.T) {
	st := func(m map[string]string) func(string) (string, bool) {
		return func(n string) (string, bool) { s, ok := m[n]; return s, ok }
	}
	if p := startupProblems(false, st(map[string]string{"MirrorStandard": "Ready"})); len(p) != 0 {
		t.Fatalf("clean standard: %v", p)
	}
	if p := startupProblems(true, st(map[string]string{"MirrorGuardian": "Running", "MirrorWorker": "Ready"})); len(p) != 0 {
		t.Fatalf("clean hardened: %v", p)
	}
	p := startupProblems(true, st(map[string]string{"MirrorGuardian": "Disabled", "MirrorStandard": "Ready"}))
	j := strings.Join(p, "|")
	for _, w := range []string{"MirrorGuardian is turned off", "MirrorWorker is missing", "MirrorStandard is a leftover"} {
		if !strings.Contains(j, w) {
			t.Fatalf("missing %q in %v", w, p)
		}
	}
}

func TestHealthEndpoints(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	_ = a.updateConfig(func(c *Config) { c.Tunnel = "none" })
	code, m := adminDo(t, a, "GET", "/admin/health", "")
	cs, _ := m["checks"].([]any)
	if code != 200 || len(cs) < 4 {
		t.Fatalf("health: %d %v", code, m)
	}
	if first, _ := cs[0].(map[string]any); first["id"] != "running" {
		t.Fatalf("order: %v", cs)
	}
	// selfcheck: loopback only, no secrets
	rr := rawAdmin(a, "GET", "/admin/selfcheck", a.cfg().AdminAddr, nil)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), version) {
		t.Fatalf("selfcheck: %d %s", rr.Code, rr.Body.String())
	}
	if rr := rawAdmin(a, "GET", "/admin/selfcheck", "example-pc.tail.ts.net", nil); rr.Code != 403 {
		t.Fatalf("remote selfcheck must be refused: %d", rr.Code)
	}
	// repair bumps the tunnel kick
	before := a.tunnelKick.Load()
	code, _ = adminDo(t, a, "POST", "/admin/repair", "{}")
	if code != 200 || a.tunnelKick.Load() != before+1 {
		t.Fatalf("repair: %d kick %d", code, a.tunnelKick.Load())
	}
}
