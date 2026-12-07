package main

import (
	"fmt"
	"net/http"
)

// defaultWidens reports whether switching what happens to "other folders" gives the AI more reach.
// Reads and writes are judged separately: Read only -> Approval lets the AI change files (after a Yes),
// Approval -> Read only lets it read without asking. Both need a Yes on the PC.
func defaultWidens(old, nu string) bool {
	norm := func(l string) string {
		if l == "" {
			return LvlGate
		}
		return l
	}
	old, nu = norm(old), norm(nu)
	reads := map[string]int{LvlSecret: 0, LvlGate: 1, LvlLocked: 2, LvlAsk: 2}
	writes := map[string]int{LvlSecret: 0, LvlLocked: 1, LvlGate: 2, LvlAsk: 2}
	return reads[nu] > reads[old] || writes[nu] > writes[old]
}

// registerLive adds the Live page's endpoints: what is running now, and the owner's stop buttons.
func (a *App) registerLive(m *http.ServeMux) {
	m.HandleFunc("GET /admin/live", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"jobs": []any{}, "grants": a.store.Grants()}
		res, err := a.ex.Exec("jobs", nil, nil, a.polSnap())
		if err != nil {
			out["error"] = err.Error()
		} else if jobs, ok := res["jobs"].([]map[string]any); ok {
			for _, j := range jobs {
				if c, ok := j["command"].(string); ok {
					j["command"] = a.redactTokens(c)
				}
				if t, ok := a.store.Get(fmt.Sprint(j["task"])); ok {
					j["goal"] = truncate(t.Goal, 120)
				}
			}
			out["jobs"] = jobs
		} else if jobs, ok := res["jobs"].([]any); ok { // came back from the helper as plain JSON
			for _, x := range jobs {
				j, _ := x.(map[string]any)
				if j == nil {
					continue
				}
				if c, ok := j["command"].(string); ok {
					j["command"] = a.redactTokens(c)
				}
				if t, ok := a.store.Get(fmt.Sprint(j["task"])); ok {
					j["goal"] = truncate(t.Goal, 120)
				}
			}
			out["jobs"] = jobs
		}
		writeJSON(w, 200, out)
	}))
	m.HandleFunc("GET /admin/procs", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		res, err := a.ex.Exec("procs", nil, map[string]any{"q": r.URL.Query().Get("q"), "top": 300}, a.polSnap())
		if err != nil {
			writeJSON(w, 200, map[string]any{"processes": []any{}, "error": err.Error()})
			return
		}
		writeJSON(w, 200, res)
	}))
	m.HandleFunc("POST /admin/proc/stop", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			PID   int    `json:"pid"`
			Name  string `json:"name"`
			Force bool   `json:"force"`
		}
		_ = readBody(r, &b)
		res, err := a.ex.Exec("kill_proc", nil, map[string]any{"pid": b.PID, "name": b.Name, "force": b.Force, "owner_force": true}, a.polSnap())
		a.audit.Log("proc.stop", map[string]any{"by": "owner", "pid": b.PID, "name": b.Name, "force": b.Force, "ok": err == nil})
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		res["ok"] = true
		writeJSON(w, 200, res)
	}))
	m.HandleFunc("POST /admin/job/stop", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			ID  string `json:"id"`
			All bool   `json:"all"`
		}
		_ = readBody(r, &b)
		op, args := "kill_job", map[string]any{"id": b.ID}
		if b.All {
			op, args = "kill_jobs", map[string]any{"all": true}
		}
		res, err := a.ex.Exec(op, nil, args, a.polSnap())
		a.audit.Log("job.stop", map[string]any{"by": "owner", "job": b.ID, "all": b.All, "ok": err == nil})
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		res["ok"] = true
		writeJSON(w, 200, res)
	}))
	m.HandleFunc("POST /admin/grants/forget", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		a.store.ForgetGrants("")
		a.audit.Log("grants.forget", map[string]any{"by": "owner"})
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
}
