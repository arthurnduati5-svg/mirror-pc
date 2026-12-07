package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Signing in to the dashboard never dead-ends. If the browser has no sign-in (new browser, cleared cookies, lost
// passcode), the page offers "Sign in with a box on this PC": Mirror shows a Yes/No box on the desktop and, on Yes,
// signs that one browser in. In protected mode the box belongs to the elevated Guardian, so programs running with
// normal rights (including an AI's commands) cannot click it.

type signinReq struct {
	state    string // pending | yes | no | expired
	created  time.Time
	consumed bool
}

type signinBook struct {
	mu   sync.Mutex
	reqs map[string]*signinReq
}

func (b *signinBook) get(id string) *signinReq {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reqs[id]
}

func isLoopbackHost(h string) bool {
	host, _, err := net.SplitHostPort(h)
	if err != nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *App) registerSignin(m *http.ServeMux) {
	book := a.signinBook()
	m.HandleFunc("POST /admin/signin/request", func(w http.ResponseWriter, r *http.Request) {
		if !a.hostOK(r) || r.Header.Get("X-Mirror") != "1" {
			http.Error(w, "forbidden", 403)
			return
		}
		if !isLoopbackHost(r.Host) {
			writeJSON(w, 403, map[string]any{"error": "Open the dashboard on the PC itself to use this."})
			return
		}
		if !a.lim.allow("signin", 4, 10*time.Minute) {
			writeJSON(w, 429, map[string]any{"error": "Too many tries. Wait a few minutes."})
			return
		}
		book.mu.Lock()
		for id, q := range book.reqs { // forget old ones
			if time.Since(q.created) > 10*time.Minute {
				delete(book.reqs, id)
			}
			if q.state == "pending" && time.Since(q.created) < 2*time.Minute {
				book.mu.Unlock()
				writeJSON(w, 200, map[string]any{"id": id, "note": "A box is already waiting on your PC."})
				return
			}
		}
		id := newToken(16)
		q := &signinReq{state: "pending", created: time.Now()}
		book.reqs[id] = q
		book.mu.Unlock()
		a.audit.Log("dashboard.signin-asked", nil)
		go func() {
			res := a.confirmFn("Mirror: sign in?", "A browser on this PC is asking to open your Mirror dashboard.\n\nYES = sign it in     NO = refuse\n\nClick YES only if you just pressed \"Sign in with a box on this PC\" yourself.\n(The AI cannot click this box.)", 2*time.Minute)
			book.mu.Lock()
			switch res {
			case 6:
				q.state = "yes"
			case 7:
				q.state = "no"
			default:
				q.state = "expired"
			}
			book.mu.Unlock()
			a.audit.Log("dashboard.signin-answered", map[string]any{"state": q.state})
		}()
		writeJSON(w, 200, map[string]any{"id": id})
	})
	m.HandleFunc("GET /admin/signin/poll", func(w http.ResponseWriter, r *http.Request) {
		if !a.hostOK(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		q := book.get(r.URL.Query().Get("id"))
		if q == nil {
			writeJSON(w, 404, map[string]any{"state": "unknown"})
			return
		}
		book.mu.Lock()
		state, consumed := q.state, q.consumed
		if state == "yes" && !consumed {
			q.consumed = true
		}
		book.mu.Unlock()
		if state == "yes" && consumed {
			state = "expired" // the sign-in was already handed out once
		}
		if state == "yes" {
			http.SetCookie(w, &http.Cookie{Name: "mirror_admin", Value: a.sessionValue(), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 180 * 86400})
			a.audit.Log("dashboard.login", map[string]any{"via": "pc-box"})
		}
		writeJSON(w, 200, map[string]any{"state": state})
	})
}

func (a *App) signinBook() *signinBook {
	a.signinOnce.Do(func() { a.signins = &signinBook{reqs: map[string]*signinReq{}} })
	return a.signins
}
