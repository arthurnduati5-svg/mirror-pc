package main

import (
	"crypto/subtle"
	"net/http"
	"sort"
	"strings"
	"time"
)

// A Link is one connector address for one AI app. The "Main link" (Config.Token) always exists and is what the
// first install printed; extra links can be named, revoked on their own, and set to expire.
// Before this, every AI shared one secret and the only way to cut one off was to cut them all off.

// Link is stored in Config.Links.
type Link struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Token   string `json:"token"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires,omitempty"` // unix seconds; 0 = never
}

const mainLinkName = "Main link"

// matchLink finds which link a secret belongs to. Every candidate is compared so timing does not reveal a match.
// ok is false for an unknown, revoked or expired secret.
func (a *App) matchLink(tok string) (id, name string, ok bool) {
	c := a.cfg()
	found := false
	if subtle.ConstantTimeCompare([]byte(tok), []byte(c.Token)) == 1 {
		id, name, found = "main", mainLinkName, true
	}
	now := time.Now().Unix()
	for _, l := range c.Links {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(l.Token)) == 1 && (l.Expires == 0 || l.Expires > now) && !found {
			id, name, found = l.ID, l.Name, true
		}
	}
	return id, name, found
}

// allTokens lists every live secret, so they can be hidden from anything shown on screen.
func (a *App) allTokens() []string {
	c := a.cfg()
	out := []string{c.Token}
	for _, l := range c.Links {
		out = append(out, l.Token)
	}
	return out
}

// redactTokens hides every connector secret in text.
func (a *App) redactTokens(s string) string {
	for _, t := range a.allTokens() {
		if t != "" {
			s = strings.ReplaceAll(s, t, "[redacted]")
		}
	}
	return s
}

func (a *App) touchLink(id string) {
	a.linkMu.Lock()
	if a.linkSeen == nil {
		a.linkSeen = map[string]int64{}
	}
	prev := a.linkSeen[id]
	now := time.Now().Unix()
	a.linkSeen[id] = now
	a.linkMu.Unlock()
	if prev == 0 || now-prev > 30*60 { // first use since Mirror started, or back after a long quiet spell
		name := mainLinkName
		for _, l := range a.cfg().Links {
			if l.ID == id {
				name = l.Name
			}
		}
		a.audit.Log("link.connected", map[string]any{"name": name, "first": prev == 0})
	}
}

func (a *App) linkLastSeen(id string) int64 {
	a.linkMu.Lock()
	defer a.linkMu.Unlock()
	return a.linkSeen[id]
}

// registerLinks adds the dashboard endpoints that manage links.
func (a *App) registerLinks(m *http.ServeMux) {
	m.HandleFunc("GET /admin/links", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		c := a.cfg()
		now := time.Now().Unix()
		out := []map[string]any{{"id": "main", "name": mainLinkName, "url": a.mcpURL(), "local_url": a.localMCPURL(), "never": true,
			"last_seen": a.linkLastSeen("main"), "main": true}}
		ls := append([]Link(nil), c.Links...)
		sort.Slice(ls, func(i, j int) bool { return ls[i].Created > ls[j].Created })
		for _, l := range ls {
			out = append(out, map[string]any{"id": l.ID, "name": l.Name, "url": a.mcpURLFor(l.Token),
				"local_url": "http://" + c.APIAddr + "/s/" + l.Token + "/mcp", "created": l.Created, "expires": l.Expires,
				"expired": l.Expires != 0 && l.Expires <= now, "last_seen": a.linkLastSeen(l.ID)})
		}
		writeJSON(w, 200, map[string]any{"links": out, "now": now})
	}))
	m.HandleFunc("POST /admin/link/new", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Name  string  `json:"name"`
			Hours float64 `json:"hours"`
		}
		_ = readBody(r, &b)
		name := strings.TrimSpace(b.Name)
		if name == "" || len(name) > 40 {
			writeJSON(w, 400, map[string]any{"error": "Give the link a short name, like Claude or ChatGPT."})
			return
		}
		if b.Hours < 0 || b.Hours > 24*90 {
			writeJSON(w, 400, map[string]any{"error": "Pick a time between 1 hour and 90 days, or no limit."})
			return
		}
		if len(a.cfg().Links) >= 20 {
			writeJSON(w, 400, map[string]any{"error": "That is a lot of links. Remove ones you no longer use first."})
			return
		}
		l := Link{ID: newToken(6), Name: name, Token: newToken(32), Created: time.Now().Unix()}
		if b.Hours > 0 {
			l.Expires = time.Now().Add(time.Duration(b.Hours * float64(time.Hour))).Unix()
		}
		detail := "Name: " + name + "\n"
		if l.Expires == 0 {
			detail += "Works until you remove it."
		} else {
			detail += "Stops working by itself at " + time.Unix(l.Expires, 0).Format("Mon 2 Jan, 15:04") + "."
		}
		a.gate(w, "Create a new AI link", detail, true, func() error {
			err := a.updateConfig(func(c *Config) { c.Links = append(append([]Link(nil), c.Links...), l) })
			a.audit.Log("link.new", map[string]any{"id": l.ID, "name": l.Name, "expires": l.Expires})
			return err
		})
	}))
	m.HandleFunc("POST /admin/link/revoke", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			ID string `json:"id"`
		}
		_ = readBody(r, &b)
		if b.ID == "main" {
			writeJSON(w, 400, map[string]any{"error": "The Main link is replaced with Reset AI link in Settings."})
			return
		}
		name, found := "", false
		_ = a.updateConfig(func(c *Config) {
			var keep []Link
			for _, l := range c.Links {
				if l.ID == b.ID {
					name, found = l.Name, true
					continue
				}
				keep = append(keep, l)
			}
			c.Links = keep
		})
		if !found {
			writeJSON(w, 404, map[string]any{"error": "That link is already gone."})
			return
		}
		a.audit.Log("link.revoke", map[string]any{"id": b.ID, "name": name})
		a.store.EndForClient(name, "link removed") // stop its running jobs at once
		a.store.ForgetGrants(name)
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
}

// redactAll hides every connector secret in a tool result.
func (a *App) redactAll(res map[string]any) {
	for _, t := range a.allTokens() {
		if t != "" {
			redactOut(res, t)
		}
	}
}
