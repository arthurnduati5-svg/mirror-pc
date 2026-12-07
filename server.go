package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string][]time.Time{}} }

func (l *limiter) allow(key string, max int, per time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	h := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < per {
			h = append(h, t)
		}
	}
	if len(h) >= max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	if len(l.hits) > 2000 {
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > per {
				delete(l.hits, k)
			}
		}
	}
	return true
}

func clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		for _, h := range []string{"CF-Connecting-IP", "X-Forwarded-For"} {
			if v := r.Header.Get(h); v != "" {
				return strings.TrimSpace(strings.Split(v, ",")[0])
			}
		}
	}
	return host
}

const mcpInstructions = `You are connected to the owner's real Windows PC through Mirror.
Workflow: (1) call start_task with a one-line goal, the folders you need and write=true only if you must change things. Read-only tasks start instantly.
(2) If the state is awaiting_approval, the owner has been notified with a sound. Tell the user in one line, then call task_status with wait_seconds=30 until it is active. Never ask the user to approve inside this chat and never ask them to run commands themselves: you can run PowerShell yourself with run_powershell.
(3) Do the work with the file tools and run_powershell. Dangerous commands wait for the owner's OK the same way.
(4) Call end_task when finished and tell the user what changed. undo_task restores files if something went wrong.
Secret files and system folders are off limits by design; if something is refused, read the message and adapt instead of retrying.`

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func rpcResult(id json.RawMessage, res any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": res}
}
func rpcError(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}}
}

func toolSchema(t Tool) map[string]any {
	req := t.Required
	if req == nil {
		req = []string{}
	}
	return map[string]any{"type": "object", "properties": t.Props, "required": req}
}

func (a *App) mcpTools() []map[string]any {
	var out []map[string]any
	for _, t := range toolList() {
		out = append(out, map[string]any{
			"name": t.Name, "description": t.Desc, "inputSchema": toolSchema(t),
			"annotations": map[string]any{"readOnlyHint": t.ReadOnly, "destructiveHint": t.Destructive, "idempotentHint": t.ReadOnly, "openWorldHint": false},
		})
	}
	return out
}

func (a *App) handleRPC(req rpcReq, client string) (map[string]any, bool) {
	isNote := len(req.ID) == 0 || string(req.ID) == "null"
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := "2025-06-18"
		switch p.ProtocolVersion {
		case "2025-03-26", "2024-11-05", "2025-06-18", "2025-11-25":
			ver = p.ProtocolVersion
		}
		return rpcResult(req.ID, map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "mirror", "version": version},
			"instructions":    mcpInstructions,
		}), true
	case "ping":
		return rpcResult(req.ID, map[string]any{}), true
	case "tools/list":
		return rpcResult(req.ID, map[string]any{"tools": a.mcpTools()}), true
	case "resources/list":
		return rpcResult(req.ID, map[string]any{"resources": []any{}}), true
	case "prompts/list":
		return rpcResult(req.ID, map[string]any{"prompts": []any{}}), true
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return rpcError(req.ID, -32602, "invalid params"), true
		}
		res, err := a.CallTool(p.Name, p.Arguments, client)
		if err != nil {
			return rpcResult(req.ID, map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}}), true
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		return rpcResult(req.ID, map[string]any{"isError": false, "content": []any{map[string]any{"type": "text", "text": string(b)}}}), true
	}
	if isNote || strings.HasPrefix(req.Method, "notifications/") {
		return nil, false
	}
	return rpcError(req.ID, -32601, "method not found"), true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) handleMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK)
		return
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "this server uses plain request/response; use POST", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	client := clientLabel(r)
	trim := strings.TrimSpace(string(body))
	if strings.HasPrefix(trim, "[") {
		var batch []rpcReq
		if json.Unmarshal(body, &batch) != nil {
			writeJSON(w, 400, rpcError(nil, -32700, "parse error"))
			return
		}
		var outs []map[string]any
		for _, rq := range batch {
			if o, ok := a.handleRPC(rq, client); ok {
				outs = append(outs, o)
			}
		}
		if len(outs) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeJSON(w, 200, outs)
		return
	}
	var rq rpcReq
	if json.Unmarshal(body, &rq) != nil {
		writeJSON(w, 400, rpcError(nil, -32700, "parse error"))
		return
	}
	out, ok := a.handleRPC(rq, client)
	if !ok {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, 200, out)
}

func (a *App) openAIFunctions() []map[string]any {
	var out []map[string]any
	for _, t := range toolList() {
		out = append(out, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Desc, "parameters": toolSchema(t)}})
	}
	return out
}

func (a *App) openAPI(tok string) map[string]any {
	paths := map[string]any{}
	for _, t := range toolList() {
		paths["/api/"+t.Name] = map[string]any{"post": map[string]any{
			"operationId": t.Name, "summary": t.Name, "description": truncate(t.Desc, 290),
			"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": toolSchema(t)}}},
			"responses":   map[string]any{"200": map[string]any{"description": "result", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object"}}}}},
		}}
	}
	server := a.PublicURL()
	if server == "" {
		server = "http://" + a.cfg().APIAddr
	}
	return map[string]any{"openapi": "3.1.0", "info": map[string]any{"title": "Mirror", "version": version, "description": "Lets you work on the owner's real Windows PC: files, PowerShell, tests. Always start with start_task."},
		"servers": []any{map[string]any{"url": server + "/s/" + tok}}, "paths": paths}
}

// tokenOK checks the secret path segment and applies rate limits. On success the request carries the name of the
// link that was used (X-Mirror-Link, always overwritten here so a caller cannot forge it).
func (a *App) tokenOK(w http.ResponseWriter, r *http.Request) bool {
	ip := clientIP(r)
	r.Header.Del("X-Mirror-Link")
	if !a.lim.allow("req:"+ip, 600, time.Minute) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return false
	}
	id, name, ok := a.matchLink(r.PathValue("token"))
	if !ok {
		if !a.lim.allow("bad:"+ip, 20, time.Minute) {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return false
		}
		http.NotFound(w, r)
		return false
	}
	a.touchLink(id)
	r.Header.Set("X-Mirror-Link", name)
	return true
}

// clientLabel is what the dashboard shows for who is working: the link name, then the app that called.
func clientLabel(r *http.Request) string {
	n := r.Header.Get("X-Mirror-Link")
	ua := truncate(r.UserAgent(), 50)
	if n == "" {
		return ua
	}
	if ua == "" {
		return n
	}
	return n + " · " + ua
}

// publicMux is the only thing exposed through the tunnel.
func (a *App) publicMux() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("/s/{token}/mcp", func(w http.ResponseWriter, r *http.Request) {
		if a.tokenOK(w, r) {
			a.handleMCP(w, r)
		}
	})
	m.HandleFunc("POST /s/{token}/api/{tool}", func(w http.ResponseWriter, r *http.Request) {
		if !a.tokenOK(w, r) {
			return
		}
		var args map[string]any
		_ = json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&args)
		res, err := a.CallTool(r.PathValue("tool"), args, clientLabel(r))
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		// ChatGPT Actions drop answers over ~100k characters, so cap them with a clear hint instead
		if b, _ := json.Marshal(res); len(b) > 90000 {
			writeJSON(w, 200, map[string]any{"ok": true, "truncated": true, "result": map[string]any{
				"note": fmt.Sprintf("The answer was %d characters, too big to return. Ask for less: use search_files, read a smaller file, or add Select-Object -First 50 to the command.", len(b))}})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "result": res})
	})
	m.HandleFunc("GET /s/{token}/tools", func(w http.ResponseWriter, r *http.Request) {
		if a.tokenOK(w, r) {
			writeJSON(w, 200, a.openAIFunctions())
		}
	})
	m.HandleFunc("GET /s/{token}/gpt-instructions", func(w http.ResponseWriter, r *http.Request) {
		if a.tokenOK(w, r) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprint(w, gptInstructions)
		}
	})
	m.HandleFunc("GET /s/{token}/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		if a.tokenOK(w, r) {
			writeJSON(w, 200, a.openAPI(r.PathValue("token")))
		}
	})
	m.HandleFunc("/a/{id}/{nonce}", a.handleApprovePage(true))
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	return m
}

const pageCSS = `body{font-family:system-ui,Segoe UI,sans-serif;max-width:560px;margin:8vh auto;padding:0 18px;color:#1d2330}
h1{font-size:20px}pre{background:#f3f4f7;padding:12px;border-radius:8px;white-space:pre-wrap;word-break:break-word}
button{font-size:17px;padding:12px 22px;border-radius:10px;border:0;margin-right:10px;cursor:pointer}
.ok{background:#1b7f4b;color:#fff}.no{background:#e4e6ec}small{color:#667}`

// handleApprovePage serves the Approve/Deny page. A one-time nonce is required; approval is a POST so link previews cannot approve.
func (a *App) handleApprovePage(public bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.lim.allow("appr:"+clientIP(r), 60, time.Minute) {
			http.Error(w, "slow down", 429)
			return
		}
		id, nonce := r.PathValue("id"), r.PathValue("nonce")
		ap, ok := a.store.Approval(id)
		if public && ok && ap.Kind == "config" {
			ok = false // settings changes are only ever confirmed on the PC itself
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !ok || subtle.ConstantTimeCompare([]byte(nonce), []byte(ap.Nonce)) != 1 {
			w.WriteHeader(404)
			fmt.Fprintf(w, "<style>%s</style><h1>Link not valid</h1><p>It may be old. Open the Mirror dashboard on your PC.</p>", pageCSS)
			return
		}
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			err := a.store.Decide(id, nonce, r.FormValue("d") == "approve", false)
			msg := "Done. The AI will continue on its own."
			if r.FormValue("d") != "approve" {
				msg = "Declined. The AI was told no."
			}
			if err != nil {
				msg = "Could not apply: " + err.Error()
			}
			fmt.Fprintf(w, "<meta name=viewport content='width=device-width'><style>%s</style><h1>%s</h1>", pageCSS, html.EscapeString(msg))
			return
		}
		if ap.State != "pending" {
			fmt.Fprintf(w, "<meta name=viewport content='width=device-width'><style>%s</style><h1>Already %s</h1>", pageCSS, html.EscapeString(ap.State))
			return
		}
		fmt.Fprintf(w, `<meta name=viewport content='width=device-width'><style>%s</style><h1>Mirror needs your OK</h1><pre>%s</pre>
<form method=post><button class=ok name=d value=approve>Approve</button><button class=no name=d value=deny>Deny</button></form>
<p><small>Approving lets the AI do only what is described above, only for the time shown.</small></p>`, pageCSS, html.EscapeString(ap.Detail))
	}
}

// gptInstructions is pasted into a Custom GPT (ChatGPT Plus) next to the Actions schema.
const gptInstructions = `You can work on the owner's real Windows PC through the Mirror actions.

How to work:
1. Begin every job with start_task (goal, the folders you need, write=true only if you must change files). Read-only jobs: start_readonly_task.
2. If the answer says "pending", tell the owner to look at their PC or phone for a short Yes/No, then call task_status. It waits up to 45 seconds for the answer. Never ask the owner to click anything else.
3. Use list_dir, read_file, search_files to look. Use write_file or edit_file to change files. Use run_powershell to run builds and tests. If it answers running=true the command is still working: call run_result with its job_id until running=false, and never start it again. Look at real output before you say something works.
4. If an action is refused, do not try to get around it. Say what was refused and why, and offer a different approach.
5. Finish with end_task. If something went wrong, undo_task puts every changed file back.
Keep answers short. Show the owner the real test output.`
