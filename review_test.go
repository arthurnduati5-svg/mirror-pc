package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReasonClassHidesDetails(t *testing.T) {
	for _, msg := range []string{
		`blocked: "Remove-Item C:\Users\Sam\Secret Plans\budget.xlsx -Recurse" is not allowed`,
		`path C:\Users\Sam\Documents\tax-2025.pdf is outside the task folders`,
		`cannot read /home/ann/.ssh/id_rsa (permission 600)`,
		`file 'report-final.docx' not found`,
	} {
		got := reasonClass(msg)
		for _, bad := range []string{"Sam", "Secret", "budget", "tax", "ssh", "id_rsa", "report", "xlsx", "docx", "600", "2025"} {
			if strings.Contains(strings.ToLower(got), strings.ToLower(bad)) {
				t.Errorf("%q leaked %q in %q", msg, bad, got)
			}
		}
		if got == "" {
			t.Errorf("empty class for %q", msg)
		}
	}
	if reasonClass("that path is outside the task folders") != reasonClass("that path is outside the task folders") {
		t.Fatal("must be stable")
	}
}

func TestBuildReview(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	_ = a.updateConfig(func(c *Config) { c.Tunnel = "none" })
	for i := 0; i < 6; i++ {
		a.audit.Log("tool", map[string]any{"tool": "run_powershell", "ok": false, "ms": float64(100 + i), "error": `blocked: "rm -rf C:\Users\Sam\x" is dangerous`, "command": "secret command", "path": `C:\Users\Sam\a.txt`})
	}
	a.audit.Log("tool", map[string]any{"tool": "read_file", "ok": true, "ms": float64(20000)})
	a.audit.Log("approval.decided", map[string]any{"approved": true})
	a.audit.Log("approval.decided", map[string]any{"approved": false})
	a.audit.Log("link.connected", map[string]any{"name": "Claude", "first": true})
	a.audit.Log("update.rolled-back", map[string]any{"version": "9.9.9"})
	a.audit.Log("repair", map[string]any{})
	r := a.buildReview(time.Now())
	if st := r.Tools["run_powershell"]; st.Calls != 6 || st.Failed != 6 {
		t.Fatalf("%+v", st)
	}
	if r.Approvals["allowed"] != 1 || r.Approvals["denied"] != 1 || r.Dashboard["repair"] != 1 {
		t.Fatalf("%v %v", r.Approvals, r.Dashboard)
	}
	if len(r.AppsSeen) != 1 || r.AppsSeen[0].What != "Claude" {
		t.Fatalf("%+v", r.AppsSeen)
	}
	hints := strings.Join(r.Hints, "\n")
	if !strings.Contains(hints, "run_powershell failed 6 of 6") || !strings.Contains(hints, "rolled-back") {
		t.Fatalf("hints: %s", hints)
	}
	b, _ := json.Marshal(r)
	for _, bad := range []string{"secret command", `a.txt`, `Users`, "rm -rf"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("review leaked %q: %s", bad, b)
		}
	}
	// entries older than 24 hours are not counted
	if r2 := a.buildReview(time.Now().Add(48 * time.Hour)); len(r2.Tools) != 0 {
		t.Fatalf("old entries counted: %+v", r2.Tools)
	}
}

func TestWriteReviewFile(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	_ = a.updateConfig(func(c *Config) { c.Tunnel = "none" })
	home := t.TempDir()
	t.Setenv("MIRROR_USER_HOME", home)
	a.writeReview()
	b, err := os.ReadFile(reviewPath())
	if err != nil || !strings.Contains(string(b), `"privacy"`) {
		t.Fatalf("%v %s", err, b)
	}
	if code, m := adminDo(t, a, "GET", "/admin/review", ""); code != 200 || m["version"] != version {
		t.Fatalf("%d %v", code, m)
	}
}
