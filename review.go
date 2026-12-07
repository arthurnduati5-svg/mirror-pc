package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The daily review: a summary of the last 24 hours that contains no file names, commands, goals, folder paths or
// secrets. Mirror writes it to MirrorWork\mirror-review.json every hour, so any AI you connect (ChatGPT, Claude, your own
// system) can read it through Mirror and decide what to improve. Mirror's private folder stays hidden from the AI.

type reviewTool struct {
	Calls  int   `json:"calls"`
	Failed int   `json:"failed"`
	P50ms  int64 `json:"p50_ms"`
	P95ms  int64 `json:"p95_ms"`
}

type reviewCount struct {
	What  string `json:"what"`
	Count int    `json:"count"`
}

type Review struct {
	Generated  string                `json:"generated"`
	Version    string                `json:"version"`
	WindowHrs  int                   `json:"window_hours"`
	Health     []map[string]any      `json:"health"`
	Tools      map[string]reviewTool `json:"tools"`
	Refusals   []reviewCount         `json:"refusals"`
	Approvals  map[string]int        `json:"approvals"`
	Dashboard  map[string]int        `json:"dashboard"`
	Updates    []map[string]string   `json:"updates"`
	AppsSeen   []reviewCount         `json:"ai_apps"`
	Hints      []string              `json:"hints"`
	Privacy    string                `json:"privacy"`
	UpdateInfo UpdState              `json:"update_state"`
}

var (
	reQuoted = regexp.MustCompile(`"[^"]*"|'[^']*'|` + "`[^`]*`")
	rePathy  = regexp.MustCompile(`(?i)[a-z]:\\\S*|\\\\\S+|/[\w.\-/]+|\b[\w.\-]+\.(exe|ps1|txt|md|json|go|py|js|zip|docx?|xlsx?)\b`)
	reNums   = regexp.MustCompile(`\d+`)
	reSpaces = regexp.MustCompile(`\s+`)
)

// reasonClass turns an error message into a short, generic class with names, paths and numbers removed.
func reasonClass(msg string) string {
	s := strings.ToLower(msg)
	s = reQuoted.ReplaceAllString(s, "")
	s = rePathy.ReplaceAllString(s, "")
	s = reNums.ReplaceAllString(s, "#")
	s = reSpaces.ReplaceAllString(strings.TrimSpace(s), " ")
	if i := strings.IndexAny(s, ".:("); i > 12 {
		s = s[:i]
	}
	return truncate(strings.TrimSpace(s), 80)
}

func topCounts(m map[string]int, n int) []reviewCount {
	var out []reviewCount
	for k, v := range m {
		out = append(out, reviewCount{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].What < out[j].What
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func pctl(ms []int64, p float64) int64 {
	if len(ms) == 0 {
		return 0
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
	i := int(float64(len(ms)-1) * p)
	return ms[i]
}

func (a *App) buildReview(now time.Time) Review {
	cut := now.Add(-24 * time.Hour)
	r := Review{Generated: now.Format(time.RFC3339), Version: version, WindowHrs: 24, Tools: map[string]reviewTool{},
		Approvals: map[string]int{}, Dashboard: map[string]int{}, Updates: []map[string]string{},
		Privacy: "No file names, folder paths, commands, goals or secrets are included. Only counts, timings and generic reasons."}
	durs := map[string][]int64{}
	refusals := map[string]int{}
	apps := map[string]int{}
	for _, e := range a.audit.Tail(20000) {
		ts, err := time.Parse(time.RFC3339, e.TS)
		if err != nil || ts.Before(cut) {
			continue
		}
		d := e.Data
		switch {
		case e.Kind == "tool":
			name, _ := d["tool"].(string)
			st := r.Tools[name]
			st.Calls++
			if ok, _ := d["ok"].(bool); !ok {
				st.Failed++
				if msg, _ := d["error"].(string); msg != "" {
					refusals[reasonClass(msg)]++
				}
			}
			if ms, ok := d["ms"].(float64); ok {
				durs[name] = append(durs[name], int64(ms))
			}
			r.Tools[name] = st
		case e.Kind == "approval.decided":
			if ok, _ := d["approved"].(bool); ok {
				r.Approvals["allowed"]++
			} else {
				r.Approvals["denied"]++
			}
		case e.Kind == "approval.expired":
			r.Approvals["expired"]++
		case e.Kind == "approval.command" || e.Kind == "approval.config" || e.Kind == "task.new":
			r.Approvals["asked"]++
		case e.Kind == "dashboard.login" || e.Kind == "dashboard.login-failed" || e.Kind == "repair" || e.Kind == "pause" || e.Kind == "grants.forget" || e.Kind == "dashboard.signin-asked":
			r.Dashboard[strings.TrimPrefix(e.Kind, "dashboard.")]++
		case strings.HasPrefix(e.Kind, "update."):
			v, _ := d["version"].(string)
			r.Updates = append(r.Updates, map[string]string{"event": strings.TrimPrefix(e.Kind, "update."), "version": v})
		case e.Kind == "link.connected":
			n, _ := d["name"].(string)
			apps[n]++
		}
	}
	for name, st := range r.Tools {
		st.P50ms, st.P95ms = pctl(durs[name], 0.5), pctl(durs[name], 0.95)
		r.Tools[name] = st
	}
	r.Refusals = topCounts(refusals, 8)
	r.AppsSeen = topCounts(apps, 8)
	for _, c := range a.healthChecks() {
		r.Health = append(r.Health, map[string]any{"id": c.ID, "ok": c.OK, "detail": truncate(c.Detail, 160)})
		if !c.OK {
			r.Hints = append(r.Hints, "Health check failing: "+c.Title+". "+c.Fix)
		}
	}
	for name, st := range r.Tools {
		if st.Calls >= 5 && st.Failed*3 >= st.Calls {
			r.Hints = append(r.Hints, name+" failed "+itoa(st.Failed)+" of "+itoa(st.Calls)+" times: look at the refusal reasons and improve the advice the AI is given.")
		}
		if st.P95ms > 15000 && st.Calls >= 3 {
			r.Hints = append(r.Hints, name+" is slow (95% finish under "+itoa(int(st.P95ms/1000))+" s): look for a faster way.")
		}
	}
	if r.Dashboard["login-failed"] >= 3 {
		r.Hints = append(r.Hints, "Several wrong dashboard passcodes: check whether someone is guessing, or whether the sign-in page confuses you.")
	}
	for _, u := range r.Updates {
		if u["event"] == "rolled-back" || u["event"] == "refused" || u["event"] == "failed" {
			r.Hints = append(r.Hints, "An update was "+u["event"]+" (version "+u["version"]+"): fix before shipping again.")
		}
	}
	sort.Strings(r.Hints)
	r.UpdateInfo = a.updaterRef().State()
	r.UpdateInfo.Staged, r.UpdateInfo.StagedSHA = "", ""
	return r
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func reviewPath() string {
	home := os.Getenv("MIRROR_USER_HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, "MirrorWork", "mirror-review.json")
}

func (a *App) writeReview() {
	b, err := json.MarshalIndent(a.buildReview(time.Now()), "", "  ")
	if err != nil {
		return
	}
	p := reviewPath()
	if os.MkdirAll(filepath.Dir(p), 0o755) == nil {
		_ = atomicWrite(p, b)
	}
}

func (a *App) registerReview(m *http.ServeMux) {
	m.HandleFunc("GET /admin/review", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, a.buildReview(time.Now()))
	}))
}
