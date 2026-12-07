package main

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

func (a *App) registerUpdate(m *http.ServeMux) {
	info := func() map[string]any {
		c := a.cfg()
		u := c.updateCfg()
		return map[string]any{"state": a.updaterRef().State(), "repo": u.Repo, "key_set": u.PubKey != "", "auto": u.Auto,
			"hour": *u.Hour, "min": *u.Min, "hardened": c.Hardened}
	}
	m.HandleFunc("GET /admin/update", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, info())
	}))
	m.HandleFunc("POST /admin/update/check", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		a.updaterRef().Check(ctx)
		writeJSON(w, 200, info())
	}))
	m.HandleFunc("POST /admin/update/install", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.updaterRef().Install(true); err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, info())
	}))
	m.HandleFunc("POST /admin/update/settings", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Repo   *string `json:"repo"`
			PubKey *string `json:"pubkey"`
			Auto   *bool   `json:"auto"`
			Hour   *int    `json:"hour"`
			Min    *int    `json:"min"`
		}
		_ = readBody(r, &b)
		cur := a.cfg().updateCfg()
		next := cur
		widen := false
		detail := ""
		if b.Repo != nil {
			rp := strings.TrimSpace(*b.Repo)
			if rp != "" && !reRepo.MatchString(rp) {
				writeJSON(w, 400, map[string]any{"error": "Write the repository as owner/name, for example yourname/mirror-releases."})
				return
			}
			if rp != cur.Repo {
				next.Repo, widen = rp, true
				detail += "Updates come from GitHub repository: " + rp + "\n"
			}
		}
		if b.PubKey != nil {
			k := strings.ToLower(strings.TrimSpace(*b.PubKey))
			if raw, err := hex.DecodeString(k); err != nil || len(raw) != 32 {
				writeJSON(w, 400, map[string]any{"error": "The update key is 64 letters and digits (0-9, a-f). Copy it again."})
				return
			}
			if k != cur.PubKey {
				next.PubKey, widen = k, true
				detail += "Only builds signed with update key " + k[:8] + "… will be installed.\n"
			}
		}
		if b.Auto != nil {
			next.Auto = *b.Auto
			if !cur.Auto && *b.Auto {
				widen = true
				detail += "Mirror installs signed updates by itself every day.\n"
			}
		}
		if b.Hour != nil && *b.Hour >= 0 && *b.Hour < 24 {
			next.Hour = b.Hour
		}
		if b.Min != nil && *b.Min >= 0 && *b.Min < 60 {
			next.Min = b.Min
		}
		if detail == "" {
			detail = "Update time or switch changed."
		}
		a.gate(w, "Change how Mirror updates itself", detail, widen, func() error {
			err := a.updateConfig(func(c *Config) { n := next; c.Update = &n })
			a.audit.Log("config.update", map[string]any{"repo": next.Repo, "auto": next.Auto})
			return err
		})
	}))
}
