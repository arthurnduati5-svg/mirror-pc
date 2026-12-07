package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// pbkdf2 (SHA-256) – small, stdlib-only.
func pbkdf2(pass, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, pass)
	var out []byte
	for block := 1; len(out) < keyLen; block++ {
		prf.Reset()
		prf.Write(salt)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(block))
		prf.Write(b[:])
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

const passIter = 150000

func hashPass(pass, saltHex string) string {
	salt, _ := hex.DecodeString(saltHex)
	return hex.EncodeToString(pbkdf2([]byte(pass), salt, passIter, 32))
}

func (a *App) passOK(pass string) bool {
	c := a.cfg()
	if c.PassHash == "" || c.PassSalt == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashPass(pass, c.PassSalt)), []byte(c.PassHash)) == 1
}

// sessionValue is the login cookie: it changes whenever the passcode or admin token changes.
func (a *App) sessionValue() string {
	c := a.cfg()
	if c.AdminHash == "" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(c.AdminHash+c.PassHash))
	m.Write([]byte("mirror-session-v1"))
	return "s." + hex.EncodeToString(m.Sum(nil))
}

const loginHead = `<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>Mirror</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f4f5f8;color:#141a26;font:16px "Segoe UI Variable Text","Segoe UI",system-ui,sans-serif}
.card{width:min(380px,90vw);background:#fff;border:1px solid #e4e7ed;border-radius:16px;padding:28px;box-shadow:0 20px 50px #1a2a4a14}
h1{margin:0 0 4px;font-size:22px}p{color:#5f6b7e;margin:0 0 18px;font-size:14px;line-height:1.45}
input{width:100%;box-sizing:border-box;padding:12px 14px;border-radius:10px;border:1px solid #d5dae3;background:#f6f7fa;color:inherit;font-size:16px}
button{margin-top:12px;width:100%;padding:12px;border:0;border-radius:10px;background:#2e5cf0;color:#fff;font-size:16px;font-weight:600;cursor:pointer}
button.alt{background:#eceff5;color:#141a26}hr{border:0;border-top:1px solid #e4e7ed;margin:20px 0}
#e,#s{font-size:13px;min-height:18px;margin-top:10px}#e{color:#c23a2f}#s{color:#5f6b7e}
@media(prefers-color-scheme:dark){body{background:#0b0e13;color:#e8ecf3}.card{background:#141922;border-color:#232b38;box-shadow:0 20px 60px #0008}p,#s{color:#97a3b6}input{background:#1a202b;border-color:#2f3948}button{background:#7c9dff;color:#0b0e13}button.alt{background:#232b38;color:#e8ecf3}hr{border-color:#232b38}#e{color:#ff7d73}}</style><div class=card><h1>Mirror</h1>`

const loginPassForm = `<form onsubmit="return go(event)"><p>Enter your dashboard passcode.</p>
<input id=p type=password autofocus autocomplete=current-password placeholder=Passcode><button>Open dashboard</button></form><hr>`

const loginBoxPart = `<p>No passcode, or lost it? Mirror can ask you on this PC.</p>
<button class=alt id=b onclick="box()">Sign in with a box on this PC</button><div id=e></div><div id=s></div></div>
<script>async function go(ev){ev.preventDefault();const r=await fetch('/admin/login',{method:'POST',headers:{'X-Mirror':'1','Content-Type':'application/json'},body:JSON.stringify({passcode:document.getElementById('p').value})});
if(r.ok){location.href='/'}else{const j=await r.json().catch(()=>({}));document.getElementById('e').textContent=j.error||'Wrong passcode'}return false}
async function box(){const e=document.getElementById('e'),s=document.getElementById('s');e.textContent='';
const r=await fetch('/admin/signin/request',{method:'POST',headers:{'X-Mirror':'1','Content-Type':'application/json'},body:'{}'});const j=await r.json().catch(()=>({}));
if(!r.ok){e.textContent=j.error||'Could not ask. Try again in a moment.';return}
s.textContent='Look at your PC: click Yes in the box that just appeared.';document.getElementById('b').disabled=true;
for(let i=0;i<150;i++){await new Promise(x=>setTimeout(x,1000));const p=await fetch('/admin/signin/poll?id='+j.id);const q=await p.json().catch(()=>({}));
if(q.state==='yes'){location.href='/';return}if(q.state==='no'){s.textContent='';e.textContent='You said No on the PC. Nothing was opened.';document.getElementById('b').disabled=false;return}
if(q.state==='expired'||q.state==='unknown'){s.textContent='';e.textContent='The box timed out. Press the button to try again.';document.getElementById('b').disabled=false;return}}}</script>`

// loginHTML is the sign-in page: passcode if one is set, and always the box on the PC, so nobody is ever locked out.
func loginHTML(hasPass bool) string {
	if hasPass {
		return loginHead + loginPassForm + loginBoxPart
	}
	return loginHead + `<p>This browser is not signed in yet.</p>` + loginBoxPart
}

// reloadAuth re-reads the sign-in settings from disk, so a stale copy in memory can never lock the owner out.
func (a *App) reloadAuth() {
	c, err := loadConfig()
	if err != nil {
		return
	}
	a.cfgMu.Lock()
	a.c.AdminHash, a.c.PassHash, a.c.PassSalt = c.AdminHash, c.PassHash, c.PassSalt
	a.cfgMu.Unlock()
}

func (a *App) registerAdmin2(m *http.ServeMux) {
	// Unauthenticated, loopback-only status for the installer and shortcuts. No secrets in it.
	m.HandleFunc("GET /admin/ping", func(w http.ResponseWriter, r *http.Request) {
		if !a.hostOK(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "version": version, "worker_alive": a.workerAlive(), "hardened": a.cfg().Hardened,
			"public_url": a.PublicURL(), "tunnel": a.cfg().Tunnel, "tunnel_status": a.TunnelStatus(), "has_passcode": a.cfg().PassHash != ""})
	})
	m.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	m.HandleFunc("POST /admin/login", func(w http.ResponseWriter, r *http.Request) {
		if !a.hostOK(r) || r.Header.Get("X-Mirror") != "1" {
			http.Error(w, "forbidden", 403)
			return
		}
		if !a.lim.allow("login", 8, 10*time.Minute) {
			writeJSON(w, 429, map[string]any{"error": "Too many tries. Wait a few minutes."})
			return
		}
		var b struct{ Passcode string }
		_ = readBody(r, &b)
		a.reloadAuth()
		if !a.passOK(b.Passcode) {
			a.audit.Log("dashboard.login-failed", nil)
			time.Sleep(700 * time.Millisecond)
			writeJSON(w, 401, map[string]any{"error": "Wrong passcode"})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "mirror_admin", Value: a.sessionValue(), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 180 * 86400})
		a.audit.Log("dashboard.login", nil)
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	m.HandleFunc("POST /admin/logout", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "mirror_admin", Value: "", Path: "/", MaxAge: -1})
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	m.HandleFunc("POST /admin/passcode", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Passcode string }
		_ = readBody(r, &b)
		if len(b.Passcode) < 6 {
			writeJSON(w, 400, map[string]any{"error": "Use at least 6 characters."})
			return
		}
		salt := newToken(16)
		h := hashPass(b.Passcode, salt)
		_ = a.updateConfig(func(c *Config) { c.PassSalt, c.PassHash = salt, h })
		a.audit.Log("config.passcode", nil)
		http.SetCookie(w, &http.Cookie{Name: "mirror_admin", Value: a.sessionValue(), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 180 * 86400})
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	m.HandleFunc("GET /admin/browse", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		res, err := a.ex.Exec("browse", nil, map[string]any{"path": r.URL.Query().Get("path")}, a.polSnap())
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, res)
	}))
	m.HandleFunc("GET /admin/check", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSpace(r.URL.Query().Get("path"))
		if p == "" {
			writeJSON(w, 400, map[string]any{"error": "type a path"})
			return
		}
		writeJSON(w, 200, a.pol.Explain(p))
	}))
	m.HandleFunc("GET /admin/task-info", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		t, ok := a.store.Get(r.URL.Query().Get("id"))
		if !ok {
			writeJSON(w, 404, map[string]any{"error": "unknown task"})
			return
		}
		res, err := a.ex.Exec("end_info", t, nil, a.polSnap())
		if err != nil {
			res = map[string]any{"error": err.Error()}
		}
		writeJSON(w, 200, res)
	}))
	m.HandleFunc("GET /admin/audit", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 || n > 500 {
			n = 150
		}
		writeJSON(w, 200, map[string]any{"audit": a.audit.Tail(n)})
	}))
	m.HandleFunc("GET /admin/checks", a.adminAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"checks": a.securityChecks()})
	}))
}

type secCheck struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"` // settings | folders | connect | none
	Warn   bool   `json:"warn,omitempty"`
}

func (a *App) securityChecks() []secCheck {
	c := a.cfg()
	var out []secCheck
	add := func(id, title string, ok bool, detail, fix string, warn bool) {
		out = append(out, secCheck{id, title, ok, detail, fix, warn})
	}
	add("hardened", "Protected mode", c.Hardened,
		map[bool]string{true: "Approvals live in a separate service the AI cannot reach.", false: "Standard mode. Re-run the installer as Administrator."}[c.Hardened], "none", false)
	add("worker", "PC helper running", !c.Hardened || a.workerAlive(), map[bool]string{true: "Responding.", false: "Not responding. It restarts by itself."}[!c.Hardened || a.workerAlive()], "none", false)
	add("passcode", "Dashboard passcode", c.PassHash != "", map[bool]string{true: "Set.", false: "Set one in Settings."}[c.PassHash != ""], "settings", c.PassHash == "")
	url := a.PublicURL()
	ts := a.TunnelStatus()
	starting := url == "" && (strings.HasPrefix(ts, "Starting") || strings.HasPrefix(ts, "Reconnecting"))
	linkDetail, linkFix := ts, "connect"
	if url != "" {
		linkDetail = strings.TrimPrefix(url, "https://")
	}
	if starting {
		linkFix = "none"
	}
	add("link", "Internet link", url != "", linkDetail, linkFix, starting)
	static := c.Tunnel == "tailscale" || c.Tunnel == "token" || c.Tunnel == "external"
	add("static", "Permanent address", static, map[bool]string{true: "Never changes.", false: "Changes when Mirror restarts."}[static], "connect", !static)
	add("mode", "Trust level", c.Mode != "handsoff", "Currently "+c.Mode+".", "settings", c.Mode == "handsoff")
	add("default", "Other folders", c.DefaultLevel != LvlAsk,
		map[string]string{"": "Asks before any access.", LvlGate: "Asks before any access.", LvlAsk: "Reads freely, asks to change.", LvlLocked: "Reads freely, never changes.", LvlSecret: "Hidden."}[c.DefaultLevel], "folders", c.DefaultLevel == LvlAsk)
	n, err := VerifyAudit(filepath.Join(a.dir, "audit.jsonl"))
	add("audit", "Activity log intact", err == nil, fmt.Sprintf("%d entries, tamper-evident.", n), "none", false)
	phone := c.NtfyTopic != ""
	add("phone", "Phone alerts", phone, map[bool]string{true: "On.", false: "Optional. Approve from your phone."}[phone], "settings", !phone)
	add("pause", "AI access switch", !a.store.Paused(), map[bool]string{true: "On.", false: "Paused."}[!a.store.Paused()], "none", a.store.Paused())
	return out
}
