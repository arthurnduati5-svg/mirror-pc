package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type App struct {
	updOnce    sync.Once
	upd        *updater
	tunnelKick atomic.Int64
	signinOnce sync.Once
	signins    *signinBook
	linkMu     sync.Mutex
	linkSeen   map[string]int64 // link id -> last time an AI used it (memory only)
	cfgMu      sync.RWMutex
	c          *Config
	dir        string
	pol        *Policy
	store      *Store
	audit      *Audit
	bk         *Backups
	noti       *Notifier
	ex         Executor
	local      *Local
	remote     *Remote

	confirmFn func(title, text string, timeout time.Duration) int
	applyMu   sync.Mutex
	applies   map[string]func()

	pubMu        sync.RWMutex
	publicURL    string
	tunnelStatus string
	started      time.Time
	lim          *limiter
}

func NewApp(c *Config) (*App, error) {
	dir := dataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	au, err := OpenAudit(dir)
	if err != nil {
		return nil, err
	}
	a := &App{c: c, dir: dir, audit: au, started: time.Now(), lim: newLimiter()}
	a.pol = NewPolicy(c)
	a.bk = NewBackups(dir)
	a.noti = &Notifier{app: a}
	a.local = &Local{bk: a.bk}
	a.ex = a.local
	a.confirmFn = osConfirm
	a.applies = map[string]func(){}
	a.store = NewStore(a, dir)
	a.tunnelStatus = "Starting"
	return a, nil
}

func (a *App) cfg() *Config {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	cp := *a.c
	return &cp
}

func (a *App) updateConfig(fn func(*Config)) error {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	fn(a.c)
	if err := saveConfig(a.c); err != nil {
		return err
	}
	a.pol.Reload(a.c)
	return nil
}

func (a *App) setPublicURL(u, status string) {
	a.pubMu.Lock()
	changed := a.publicURL != "" && a.publicURL != u && u != ""
	if u != "" {
		a.publicURL = u
	}
	a.tunnelStatus = status
	a.pubMu.Unlock()
	if changed {
		a.noti.Info("Mirror link changed", "The connector URL changed. Open the dashboard and re-paste it into your AI app.")
	}
}

func (a *App) PublicURL() string {
	if u := a.cfg().PublicURL; u != "" {
		return u
	}
	a.pubMu.RLock()
	defer a.pubMu.RUnlock()
	return a.publicURL
}

func (a *App) TunnelStatus() string {
	a.pubMu.RLock()
	defer a.pubMu.RUnlock()
	return a.tunnelStatus
}

func (a *App) mcpURLFor(tok string) string {
	if u := a.PublicURL(); u != "" {
		return u + "/s/" + tok + "/mcp"
	}
	return ""
}

func (a *App) mcpURL() string {
	if u := a.PublicURL(); u != "" {
		return u + "/s/" + a.cfg().Token + "/mcp"
	}
	return ""
}

func (a *App) localMCPURL() string {
	return "http://" + a.cfg().APIAddr + "/s/" + a.cfg().Token + "/mcp"
}

func (a *App) adminURL() string { return "http://" + a.cfg().AdminAddr }

func (a *App) approveURL(ap *Approval, public bool) string {
	c := a.cfg()
	if !public {
		return fmt.Sprintf("%s/a/%s/%s", a.adminURL(), ap.ID, ap.Nonce)
	}
	if c.Hardened && (ap.Kind == "config" || c.PublicURL == "") {
		return "" // phone links only for task/command approvals, and only on an address the owner pinned
	}
	base := a.PublicURL()
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s/a/%s/%s", base, ap.ID, ap.Nonce)
}

// askOnPC shows the Yes/No box on the PC (hardened mode) and records the answer.
func (a *App) askOnPC(ap *Approval) {
	body := truncate(ap.Detail, 900)
	if ap.Kind == "config" {
		body = "Change to Mirror's settings:\n\n" + body
	}
	res := a.confirmFn("Mirror needs your OK", body+"\n\nYES = allow     NO = deny\n(The AI cannot click this box.)", time.Duration(a.cfg().ApprovalTTLMin)*time.Minute)
	switch res {
	case 6:
		_ = a.store.Decide(ap.ID, "", true, true)
		if ap.Kind == "task" {
			a.offerWorkFolders(ap)
		}
	case 7:
		_ = a.store.Decide(ap.ID, "", false, true)
	}
}

func (a *App) putApply(id string, f func()) {
	a.applyMu.Lock()
	a.applies[id] = f
	a.applyMu.Unlock()
}

func (a *App) takeApply(id string) func() {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	f := a.applies[id]
	delete(a.applies, id)
	return f
}

// requestConfigChange asks the owner (on the PC) before a change that widens what the AI may do.
func (a *App) requestConfigChange(summary, detail string, apply func()) *Approval {
	ap := a.store.NewConfigApproval(summary, detail)
	a.putApply(ap.ID, apply)
	return ap
}

func absPath(p string) string {
	p = expandEnv(p)
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

// alwaysAllowCandidates lists the job's folders that could become Work folders: ones that currently
// need approval, are not a drive root, and sit at least three levels deep.
func (a *App) alwaysAllowCandidates(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	home := ""
	if h, err := os.UserHomeDir(); err == nil {
		home = normPath(h)
	}
	for _, raw := range paths {
		p := absPath(raw)
		n := normPath(p)
		if n == "" || seen[n] || isRoot(n) || a.pol.Secret(p) {
			continue
		}
		if l := a.pol.Level(n); l != LvlGate && l != LvlAsk {
			continue
		}
		parts := strings.FieldsFunc(n, func(r rune) bool { return r == '\\' || r == '/' })
		depth := len(parts)
		if runtime.GOOS == "windows" && depth > 0 && strings.HasSuffix(parts[0], ":") {
			depth--
		}
		if depth < 2 || n == home || strings.HasPrefix(home, n+string(filepath.Separator)) {
			continue
		}
		seen[n] = true
		out = append(out, p)
	}
	return out
}

// offerWorkFolders is the follow-up box after a Yes: make these folders Work folders so the owner is not asked again.
func (a *App) offerWorkFolders(ap *Approval) {
	t, ok := a.store.Get(ap.TaskID)
	if !ok {
		return
	}
	cands := a.alwaysAllowCandidates(t.Paths)
	if len(cands) == 0 {
		return
	}
	body := "Stop asking about " + map[bool]string{true: "this folder", false: "these folders"}[len(cands) == 1] + "?\n\n" + strings.Join(cands, "\n") +
		"\n\nYES = make " + map[bool]string{true: "it a Work folder", false: "them Work folders"}[len(cands) == 1] + ": the AI can read and change files there without asking, with backups and undo.\nNO = only this time.\n(The AI cannot click this box.)"
	if a.confirmFn("Mirror: always allow?", body, time.Duration(a.cfg().ApprovalTTLMin)*time.Minute) != 6 {
		return
	}
	err := a.updateConfig(func(c *Config) {
		keep := c.Zones[:0:0]
		for _, z := range c.Zones {
			drop := false
			for _, p := range cands {
				if normPath(z.Path) == normPath(p) {
					drop = true
				}
			}
			if !drop {
				keep = append(keep, z)
			}
		}
		for _, p := range cands {
			keep = append(keep, ZoneCfg{p, LvlWork})
		}
		c.Zones = keep
	})
	a.audit.Log("config.zones", map[string]any{"via": "pc-box", "work": cands, "ok": err == nil})
}
