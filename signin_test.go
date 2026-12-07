package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func rawAdmin(a *App, method, path, host string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.Host = host
	req.Header.Set("X-Mirror", "1")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	a.adminMux().ServeHTTP(rec, req)
	return rec
}

func pollState(t *testing.T, a *App, id string) (string, *http.Cookie) {
	t.Helper()
	rec := rawAdmin(a, "GET", "/admin/signin/poll?id="+id, a.cfg().AdminAddr, nil)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	var ck *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "mirror_admin" {
			ck = c
		}
	}
	s, _ := m["state"].(string)
	return s, ck
}

func waitState(t *testing.T, a *App, id, want string) *http.Cookie {
	t.Helper()
	var last string
	for i := 0; i < 100; i++ {
		s, ck := pollState(t, a, id)
		last = s
		if s == want {
			return ck
		}
		if s != "pending" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("want state %q, last %q", want, last)
	return nil
}

func TestLoginPageNeverDeadEnds(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	// no passcode set, not signed in: the page offers the PC box, not a command to run in a terminal
	rec := rawAdmin(a, "GET", "/", a.cfg().AdminAddr, nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Sign in with a box on this PC") {
		t.Fatalf("must offer the box: %d %s", rec.Code, body)
	}
	if strings.Contains(body, "mirror init") || strings.Contains(body, "reset-admin") {
		t.Fatal("must not send people to the command line")
	}
	if strings.Contains(body, "passcode") && strings.Contains(body, "type=password") {
		t.Fatal("no passcode field when no passcode is set")
	}
	// with a passcode, both options show
	_ = a.updateConfig(func(c *Config) { c.PassSalt, c.PassHash = "s", "h" })
	body = rawAdmin(a, "GET", "/", a.cfg().AdminAddr, nil).Body.String()
	if !strings.Contains(body, "type=password") || !strings.Contains(body, "Sign in with a box on this PC") {
		t.Fatal("passcode form and the box must both show")
	}
	// API calls get a clear JSON 401, not a page
	rec = rawAdmin(a, "GET", "/admin/state", a.cfg().AdminAddr, nil)
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "Not signed in") {
		t.Fatalf("api: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSignInWithBoxOnPC(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	var shown strings.Builder
	a.confirmFn = func(title, text string, d time.Duration) int { shown.WriteString(text); return 6 }
	rec := rawAdmin(a, "POST", "/admin/signin/request", a.cfg().AdminAddr, nil)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	id, _ := m["id"].(string)
	if rec.Code != 200 || id == "" {
		t.Fatalf("request: %d %s", rec.Code, rec.Body.String())
	}
	ck := waitState(t, a, id, "yes")
	if ck == nil || ck.Value == "" {
		t.Fatal("Yes must sign this browser in")
	}
	if !strings.Contains(shown.String(), "The AI cannot click") {
		t.Fatal("the box must explain itself")
	}
	// the cookie really opens the dashboard
	if rec := rawAdmin(a, "GET", "/admin/state", a.cfg().AdminAddr, ck); rec.Code != 200 {
		t.Fatalf("cookie must be accepted, got %d", rec.Code)
	}
	// a second poll cannot collect the sign-in again
	if s, c2 := pollState(t, a, id); s != "expired" || c2 != nil {
		t.Fatalf("sign-in is handed out once: %s %v", s, c2)
	}
	// a made-up cookie or id gets nothing
	if rec := rawAdmin(a, "GET", "/admin/state", a.cfg().AdminAddr, &http.Cookie{Name: "mirror_admin", Value: "s.forged"}); rec.Code != 401 {
		t.Fatalf("forged cookie: %d", rec.Code)
	}
	if s, _ := pollState(t, a, "nope"); s != "unknown" {
		t.Fatalf("unknown id: %s", s)
	}
}

func TestSignInBoxNoAndTimeout(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.confirmFn = func(string, string, time.Duration) int { return 7 }
	rec := rawAdmin(a, "POST", "/admin/signin/request", a.cfg().AdminAddr, nil)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	if ck := waitState(t, a, m["id"].(string), "no"); ck != nil {
		t.Fatal("No must not sign anyone in")
	}
}

func TestSignInBoxRules(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.confirmFn = func(string, string, time.Duration) int { time.Sleep(200 * time.Millisecond); return 7 }
	// only from the PC itself, never from another host
	_ = a.updateConfig(func(c *Config) { c.AdminHost = "example-pc.tail.ts.net" })
	if rec := rawAdmin(a, "POST", "/admin/signin/request", "example-pc.tail.ts.net", nil); rec.Code != 403 {
		t.Fatalf("remote host must be refused, got %d", rec.Code)
	}
	// wrong host entirely
	if rec := rawAdmin(a, "POST", "/admin/signin/request", "evil.example", nil); rec.Code != 403 {
		t.Fatalf("unknown host must be refused, got %d", rec.Code)
	}
	// without the header (a plain cross-site form post) it is refused
	req := httptest.NewRequest("POST", "/admin/signin/request", nil)
	req.Host = a.cfg().AdminAddr
	rec := httptest.NewRecorder()
	a.adminMux().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("missing header must be refused, got %d", rec.Code)
	}
	// one box at a time, and a rate limit
	r1 := rawAdmin(a, "POST", "/admin/signin/request", a.cfg().AdminAddr, nil)
	r2 := rawAdmin(a, "POST", "/admin/signin/request", a.cfg().AdminAddr, nil)
	if r1.Code != 200 || r2.Code != 200 || !strings.Contains(r2.Body.String(), "already waiting") {
		t.Fatalf("a second request must reuse the waiting box: %s", r2.Body.String())
	}
	for i := 0; i < 6; i++ {
		rec = rawAdmin(a, "POST", "/admin/signin/request", a.cfg().AdminAddr, nil)
	}
	if rec.Code != 429 {
		t.Fatalf("must be rate limited, got %d", rec.Code)
	}
}
