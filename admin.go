package main

import (
	"archive/zip"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

//go:embed dashboard.html
var dashboardHTML string

func (a *App) hostOK(r *http.Request) bool {
	h := strings.ToLower(r.Host)
	_, port, _ := net.SplitHostPort(a.cfg().AdminAddr)
	if x := a.cfg().AdminHost; x != "" && (h == strings.ToLower(x) || h == strings.ToLower(x)+":8443") {
		return true
	}
	return h == "127.0.0.1:"+port || h == "localhost:"+port || h == "[::1]:"+port
}

func (a *App) adminAuth(next http.HandlerFunc) http.HandlerFunc {
	inner := a.adminAuth1(next)
	return func(w http.ResponseWriter, r *http.Request) {
		// If the saved keys changed on disk (installer, reset), pick them up before judging the request.
		a.reloadAuth()
		inner(w, r)
	}
}

func (a *App) adminAuth1(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.hostOK(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		want := a.cfg().AdminHash
		good := func(tok string) bool {
			return tok != "" && subtle.ConstantTimeCompare([]byte(hashToken(tok)), []byte(want)) == 1
		}
		if t := r.URL.Query().Get("t"); good(t) {
			http.SetCookie(w, &http.Cookie{Name: "mirror_admin", Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 365 * 86400})
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
			return
		}
		c, err := r.Cookie("mirror_admin")
		sess := a.sessionValue()
		if err == nil && sess != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(sess)) == 1 {
			c = &http.Cookie{Name: "mirror_admin", Value: "ok"}
			if r.Method == http.MethodPost && r.Header.Get("X-Mirror") != "1" {
				http.Error(w, "forbidden", 403)
				return
			}
			next(w, r)
			return
		}
		if err != nil || !good(c.Value) {
			if r.Method == http.MethodGet && r.URL.Path == "/" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				fmt.Fprint(w, loginHTML(a.cfg().PassHash != ""))
				return
			}
			got := "none"
			if err == nil {
				got = hashToken(c.Value)[:6]
			}
			log.Printf("dashboard sign-in refused: cookie hash %s, expected %s", got, want[:min(6, len(want))])
			writeJSON(w, 401, map[string]any{"error": "Not signed in. Open the dashboard in your browser and sign in."})
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-Mirror") != "1" {
			http.Error(w, "forbidden", 403)
			return
		}
		next(w, r)
	}
}

func (a *App) adminState() map[string]any {
	c := a.cfg()
	return map[string]any{
		"version": version, "mode": c.Mode, "paused": a.store.Paused(),
		"public_url": a.PublicURL(), "mcp_url": a.mcpURL(), "local_mcp_url": a.localMCPURL(),
		"rest_base": strings.TrimSuffix(a.mcpURL(), "/mcp") + "/api", "tunnel": c.Tunnel, "tunnel_status": a.TunnelStatus(),
		"ntfy_topic": c.NtfyTopic, "sound": c.Sound, "hardened": c.Hardened, "worker_alive": a.workerAlive(),
		"pending": a.store.Pending(), "tasks": a.store.Tasks(),
		"zones": c.Zones, "default_level": c.DefaultLevel, "has_passcode": c.PassHash != "", "remember_minutes": c.rememberMinutes(), "admin_host": c.AdminHost, "backup_days": c.BackupDays, "audit": a.audit.Tail(40), "uptime_s": int(time.Since(a.started).Seconds()),
	}
}

func readBody(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func (a *App) adminMux() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline'; connect-src 'self'")
		fmt.Fprint(w, dashboardHTML)
	}))
	m.HandleFunc("GET /admin/state", a.adminAuth(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, a.adminState()) }))
	m.HandleFunc("POST /admin/decide", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			ID      string `json:"id"`
			Approve bool   `json:"approve"`
		}
		_ = readBody(r, &b)
		if a.cfg().Hardened {
			writeJSON(w, 403, map[string]any{"error": "In protected mode approvals are answered in the box that pops up on your PC (or from your phone link), not here."})
			return
		}
		if err := a.store.Decide(b.ID, "", b.Approve, true); err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	m.HandleFunc("POST /admin/task", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ ID, Action string }
		_ = readBody(r, &b)
		switch b.Action {
		case "end":
			a.store.End(b.ID, "ended by the owner")
			writeJSON(w, 200, map[string]any{"ok": true})
		case "undo":
			t, ok := a.store.Get(b.ID)
			if !ok {
				writeJSON(w, 400, map[string]any{"error": "unknown task"})
				return
			}
			res, err := a.ex.Exec("undo", t, nil, a.polSnap())
			a.audit.Log("undo", map[string]any{"task": b.ID, "by": "owner", "ok": err == nil})
			if err != nil {
				writeJSON(w, 400, map[string]any{"error": err.Error()})
				return
			}
			res["ok"] = true
			writeJSON(w, 200, res)
		default:
			writeJSON(w, 400, map[string]any{"error": "unknown action"})
		}
	}))
	m.HandleFunc("POST /admin/zones", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Zones []ZoneCfg }
		_ = readBody(r, &b)
		ok := map[string]bool{LvlSecret: true, LvlGate: true, LvlLocked: true, LvlAsk: true, LvlWork: true, LvlProd: true}
		var zs []ZoneCfg
		hasData := false
		for _, z := range b.Zones {
			z.Path = strings.TrimSpace(z.Path)
			if z.Path == "" || !ok[z.Level] {
				continue
			}
			if normPath(z.Path) == normPath(dataDir()) {
				hasData = true
				z.Level = LvlSecret
			}
			zs = append(zs, z)
		}
		if !hasData {
			zs = append(zs, ZoneCfg{dataDir(), LvlSecret}) // Mirror's own folder can never be exposed
		}
		old := a.cfg().Zones
		a.gate(w, "Change which folders the AI may use", zonesDiff(old, zs), zonesWiden(old, zs), func() error {
			err := a.updateConfig(func(c *Config) { c.Zones = zs })
			a.audit.Log("config.zones", map[string]any{"count": len(zs)})
			return err
		})
	}))
	m.HandleFunc("POST /admin/settings", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Mode      *string `json:"mode"`
			NtfyTopic *string `json:"ntfy_topic"`
			PublicURL *string `json:"public_url"`
			Tunnel    *string `json:"tunnel"`
			Sound     *bool   `json:"sound"`
			Default   *string `json:"default_level"`
			AdminHost *string `json:"admin_host"`
			Backup    *int    `json:"backup_days"`
			Remember  *int    `json:"remember_minutes"`
		}
		_ = readBody(r, &b)
		cur := a.cfg()
		widen := false
		var diff []string
		validMode := b.Mode != nil && (*b.Mode == "cautious" || *b.Mode == "balanced" || *b.Mode == "handsoff")
		if validMode && *b.Mode != cur.Mode {
			diff = append(diff, "mode: "+cur.Mode+" -> "+*b.Mode)
			if modeRank(*b.Mode) > modeRank(cur.Mode) {
				widen = true
			}
		}
		if b.NtfyTopic != nil && strings.TrimSpace(*b.NtfyTopic) != cur.NtfyTopic {
			diff = append(diff, "phone alert topic changes (approval texts go there)")
			widen = true
		}
		if b.PublicURL != nil && strings.TrimRight(strings.TrimSpace(*b.PublicURL), "/") != cur.PublicURL {
			diff = append(diff, "public address -> "+strings.TrimSpace(*b.PublicURL))
			widen = true
		}
		if b.Tunnel != nil && *b.Tunnel != cur.Tunnel {
			diff = append(diff, "internet tunnel -> "+*b.Tunnel)
			widen = true
		}
		validRem := b.Remember != nil && (*b.Remember == 0 || *b.Remember == 15 || *b.Remember == 60 || *b.Remember == 240)
		if validRem && *b.Remember != cur.rememberMinutes() {
			diff = append(diff, fmt.Sprintf("a Yes is remembered for %d min (was %d)", *b.Remember, cur.rememberMinutes()))
			if *b.Remember > cur.rememberMinutes() {
				widen = true
			}
		}
		validDef := false
		if b.Default != nil {
			switch *b.Default {
			case "", LvlGate, LvlLocked, LvlAsk, LvlSecret:
				validDef = true
				if *b.Default != cur.DefaultLevel && !(cur.DefaultLevel == "" && *b.Default == LvlGate) {
					diff = append(diff, "everything else on the PC -> "+orNone(*b.Default))
					if defaultWidens(cur.DefaultLevel, *b.Default) {
						widen = true
					}
				}
			}
		}
		if b.AdminHost != nil && strings.TrimSpace(*b.AdminHost) != cur.AdminHost {
			diff = append(diff, "private dashboard host -> "+strings.TrimSpace(*b.AdminHost))
			widen = true
		}
		a.gate(w, "Change Mirror's settings", strings.Join(diff, "\n"), widen, func() error {
			err := a.updateConfig(func(c *Config) {
				if validMode {
					c.Mode = *b.Mode
				}
				if b.NtfyTopic != nil {
					c.NtfyTopic = strings.TrimSpace(*b.NtfyTopic)
				}
				if b.PublicURL != nil {
					c.PublicURL = strings.TrimRight(strings.TrimSpace(*b.PublicURL), "/")
				}
				if b.Tunnel != nil {
					switch *b.Tunnel {
					case "quick", "token", "tailscale", "external", "none":
						c.Tunnel = *b.Tunnel
					}
				}
				if b.Sound != nil {
					c.Sound = *b.Sound
				}
				if validDef {
					c.DefaultLevel = *b.Default
				}
				if b.AdminHost != nil {
					c.AdminHost = strings.TrimSpace(*b.AdminHost)
				}
				if validRem {
					v := *b.Remember
					if v != c.rememberMinutes() {
						go a.store.ForgetGrants("") // a new rule starts fresh
					}
					c.RememberMin = &v
				}
				if b.Backup != nil && *b.Backup >= 1 && *b.Backup <= 365 {
					c.BackupDays = *b.Backup
				}
			})
			a.audit.Log("config.settings", map[string]any{"mode": a.cfg().Mode})
			return err
		})
	}))
	m.HandleFunc("POST /admin/pause", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Paused bool }
		_ = readBody(r, &b)
		a.store.SetPaused(b.Paused)
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	m.HandleFunc("POST /admin/rotate", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		_ = a.updateConfig(func(c *Config) { c.Token = newToken(32) })
		a.audit.Log("config.rotate-token", nil)
		writeJSON(w, 200, map[string]any{"ok": true, "mcp_url": a.mcpURL()})
	}))
	m.HandleFunc("POST /admin/test-notify", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		ap := &Approval{ID: "test", Nonce: "test", Summary: "This is a test ding. Nothing needs approving."}
		a.noti.Approval(ap, false)
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	m.HandleFunc("GET /admin/verify", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		n, err := VerifyAudit(filepath.Join(a.dir, "audit.jsonl"))
		out := map[string]any{"entries": n, "intact": err == nil}
		if err != nil {
			out["problem"] = err.Error()
		}
		writeJSON(w, 200, out)
	}))
	m.HandleFunc("GET /admin/backup", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="mirror-backup-`+time.Now().Format("20060102-1504")+`.zip"`)
		_ = writeBackupZip(w, a.dir)
	}))
	m.HandleFunc("/a/{id}/{nonce}", a.handleApprovePage(false))
	a.registerAdmin2(m)
	a.registerLive(m)
	a.registerLinks(m)
	a.registerSignin(m)
	a.registerHealth(m)
	a.registerUpdate(m)
	a.registerReview(m)
	return m
}

// writeBackupZip stores config, state and audit (not the file backups).
func writeBackupZip(w io.Writer, dir string) error {
	zw := zip.NewWriter(w)
	defer zw.Close()
	for _, name := range []string{"config.json", "state.json", "audit.jsonl"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err := f.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func restoreBackupZip(path, dir string) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		switch f.Name {
		case "config.json", "state.json", "audit.jsonl":
		default:
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(rc, 64<<20))
		rc.Close()
		if err != nil {
			return err
		}
		if err := atomicWrite(filepath.Join(dir, f.Name), b); err != nil {
			return err
		}
	}
	return nil
}

func modeRank(m string) int {
	switch m {
	case "cautious":
		return 0
	case "balanced":
		return 1
	}
	return 2
}

func zoneRank(l string) int {
	switch l {
	case LvlSecret:
		return 0
	case LvlGate:
		return 1
	case LvlLocked:
		return 2
	case LvlProd:
		return 3
	case LvlAsk:
		return 4
	}
	return 5
}

// zonesWiden reports whether the new list lets the AI do more than the old one did.
func zonesWiden(old, nu []ZoneCfg) bool {
	om, nm := map[string]string{}, map[string]string{}
	for _, z := range old {
		om[normPath(z.Path)] = z.Level
	}
	for _, z := range nu {
		nm[normPath(z.Path)] = z.Level
	}
	for p, l := range nm {
		ol, had := om[p]
		if !had {
			if zoneRank(l) >= zoneRank(LvlLocked) {
				return true
			}
			continue
		}
		if zoneRank(l) > zoneRank(ol) {
			return true
		}
	}
	for p, l := range om {
		if _, still := nm[p]; !still && (l == LvlSecret || l == LvlLocked) {
			return true // a protection was removed
		}
	}
	return false
}

func zonesDiff(old, nu []ZoneCfg) string {
	om, nm := map[string]string{}, map[string]string{}
	for _, z := range old {
		om[normPath(z.Path)] = z.Level
	}
	for _, z := range nu {
		nm[normPath(z.Path)] = z.Level
	}
	var out []string
	for p, l := range nm {
		if om[p] != l {
			out = append(out, fmt.Sprintf("%s: %s -> %s", p, orNone(om[p]), l))
		}
	}
	for p, l := range om {
		if _, ok := nm[p]; !ok {
			out = append(out, fmt.Sprintf("%s: %s -> removed", p, l))
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func orNone(s string) string {
	if s == "" {
		return "(not listed)"
	}
	return s
}

// gate applies a settings change. In protected mode a change that gives the AI more power
// must first be confirmed in the box on the PC, which the AI cannot click.
func (a *App) gate(w http.ResponseWriter, summary, detail string, widening bool, apply func() error) {
	if a.cfg().Hardened && widening {
		ap := a.requestConfigChange(summary, detail, func() { _ = apply() })
		writeJSON(w, 202, map[string]any{"ok": false, "needs_confirmation": true, "approval": ap.ID,
			"message": "Look at your PC: a box is asking you to confirm this change."})
		return
	}
	if err := apply(); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) workerAlive() bool {
	return a.remote != nil && a.remote.Alive()
}
