package main

import (
	"fmt"
	"net/http"
	"runtime"
	"sync"
	"time"
)

// Health: the same checks power the dashboard's Health card, its Repair button, and the installer's final self-check,
// so a problem is found at install time and in plain words, instead of when an AI app first fails.

type Check struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
	Repair bool   `json:"repair,omitempty"` // the Repair button can try to fix this one
}

// startupProblems lists what is wrong with Mirror's start-at-sign-in tasks. status returns a task's state and whether it exists.
func startupProblems(hardened bool, status func(string) (string, bool)) []string {
	want, other := []string{"MirrorStandard"}, []string{"MirrorGuardian", "MirrorWorker"}
	if hardened {
		want, other = other, want
	}
	var out []string
	for _, n := range want {
		st, ok := status(n)
		if !ok {
			out = append(out, n+" is missing")
		} else if st == "Disabled" {
			out = append(out, n+" is turned off")
		}
	}
	for _, n := range other {
		if _, ok := status(n); ok {
			out = append(out, n+" is a leftover from another install mode and can block the real one")
		}
	}
	return out
}

func (a *App) healthChecks() []Check {
	c := a.cfg()
	var mu sync.Mutex
	var out []Check
	add := func(k Check) { mu.Lock(); out = append(out, k); mu.Unlock() }
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }

	add(Check{ID: "running", Title: "Mirror is running", OK: true, Detail: fmt.Sprintf("Version %s, up %s.", version, humanDur(time.Since(a.started)))})

	if c.Hardened {
		ok := a.workerAlive()
		k := Check{ID: "worker", Title: "The helper that does the work is connected", OK: ok, Detail: "Connected."}
		if !ok {
			k.Detail, k.Fix, k.Repair = "The helper is not answering, so the AI cannot work yet.", "Press Repair. It restarts the helper.", true
		}
		add(k)
	}

	run(func() {
		switch c.Tunnel {
		case "none":
			add(Check{ID: "address", Title: "AI apps can reach this PC", OK: true, Detail: "Internet access is off (local only), by your choice."})
		default:
			u := a.PublicURL()
			ok := u != "" && probePublic(u)
			k := Check{ID: "address", Title: "AI apps can reach this PC", OK: ok, Detail: "The internet address answers."}
			if !ok {
				k.Detail = "The internet address is not answering (status: " + a.TunnelStatus() + ")."
				k.Fix, k.Repair = "Press Repair. If it keeps failing, open Tailscale from the system tray and make sure you are signed in.", true
			}
			add(k)
		}
	})

	run(func() {
		st := time.Now()
		_, err := a.ex.Exec("procs", nil, map[string]any{"top": 5}, a.polSnap())
		d := time.Since(st)
		k := Check{ID: "programs", Title: "Programs can be listed quickly", OK: err == nil && d < 4*time.Second, Detail: fmt.Sprintf("Took %d ms.", d.Milliseconds())}
		if !k.OK {
			if err != nil {
				k.Detail = "The helper could not list programs: " + err.Error()
			}
			k.Fix, k.Repair = "Press Repair. If it stays slow, restart the PC once.", true
		}
		add(k)
	})

	if runtime.GOOS == "windows" {
		run(func() {
			probs := startupProblems(c.Hardened, schedTaskStatus)
			k := Check{ID: "startup", Title: "Mirror starts by itself", OK: len(probs) == 0, Detail: "Starts at sign-in and is restarted every 2 minutes if it stops."}
			if len(probs) > 0 {
				k.Detail = joinSentences(probs)
				k.Fix = "Run the Mirror installer again. It repairs the start-up tasks and keeps all your settings."
			}
			add(k)
		})
	}

	if c.PassHash != "" {
		add(Check{ID: "signin", Title: "You can always sign in here", OK: true, Detail: "A passcode is set, and the box on this PC works too."})
	} else {
		add(Check{ID: "signin", Title: "You can always sign in here", OK: true, Detail: "No passcode set. A box on this PC signs you in. You can add a passcode in Settings."})
	}

	wg.Wait()
	// stable order
	order := map[string]int{"running": 0, "worker": 1, "address": 2, "programs": 3, "startup": 4, "signin": 5}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && order[out[j].ID] < order[out[j-1].ID]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func joinSentences(p []string) string {
	s := ""
	for i, x := range p {
		if i > 0 {
			s += "; "
		}
		s += x
	}
	return s + "."
}

func humanDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// repair does the safe fixes: publish the address again, restart the helper if it is down.
func (a *App) repair() []string {
	var did []string
	a.tunnelKick.Add(1)
	did = append(did, "Publishing the internet address again")
	if a.cfg().Hardened && !a.workerAlive() && a.remote != nil && a.remote.StartWorker != nil {
		go a.remote.StartWorker()
		did = append(did, "Restarting the helper")
	}
	a.audit.Log("repair", map[string]any{"by": "owner", "did": did})
	return did
}

func (a *App) registerHealth(m *http.ServeMux) {
	m.HandleFunc("GET /admin/health", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		cs := a.healthChecks()
		bad := 0
		for _, c := range cs {
			if !c.OK {
				bad++
			}
		}
		writeJSON(w, 200, map[string]any{"checks": cs, "bad": bad})
	}))
	m.HandleFunc("POST /admin/repair", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "did": a.repair()})
	}))
	// Loopback-only, no secrets: the installer reads this to print its final self-check.
	m.HandleFunc("GET /admin/selfcheck", func(w http.ResponseWriter, r *http.Request) {
		if !a.hostOK(r) || !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden", 403)
			return
		}
		type row struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			OK    bool   `json:"ok"`
			Fix   string `json:"fix,omitempty"`
		}
		var rows []row
		bad := 0
		for _, c := range a.healthChecks() {
			rows = append(rows, row{c.ID, c.Title, c.OK, c.Fix})
			if !c.OK {
				bad++
			}
		}
		writeJSON(w, 200, map[string]any{"version": version, "checks": rows, "bad": bad})
	})
}
