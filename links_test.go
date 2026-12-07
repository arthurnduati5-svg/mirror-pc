package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mcpPost(t *testing.T, url, body string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func linkTokenByName(t *testing.T, a *App, name string) string {
	t.Helper()
	for _, l := range a.cfg().Links {
		if l.Name == name {
			return l.Token
		}
	}
	t.Fatalf("no link named %q", name)
	return ""
}

func TestPerAILinks(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	srv := httptest.NewServer(a.publicMux())
	defer srv.Close()
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

	// create a Claude link that expires in 2 hours
	code, m := adminDo(t, a, "POST", "/admin/link/new", `{"name":"Claude","hours":2}`)
	if code != 200 || m["ok"] != true {
		t.Fatalf("create: %d %v", code, m)
	}
	ct := linkTokenByName(t, a, "Claude")
	if c, _ := mcpPost(t, srv.URL+"/s/"+ct+"/mcp", list); c != 200 {
		t.Fatalf("new link must work, got %d", c)
	}
	// the Main link keeps working and is not the same secret
	if ct == a.cfg().Token {
		t.Fatal("links must have their own secret")
	}
	if c, _ := mcpPost(t, srv.URL+"/s/"+a.cfg().Token+"/mcp", list); c != 200 {
		t.Fatalf("main link must keep working, got %d", c)
	}
	// jobs say which link they came through
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"start_task","arguments":{"goal":"hello","paths":[%q]}}}`, work)
	mcpPost(t, srv.URL+"/s/"+ct+"/mcp", body)
	var got *Task
	for _, tk := range a.store.Tasks() {
		if tk.Goal == "hello" {
			got = tk
		}
	}
	if got == nil || !strings.HasPrefix(got.Client, "Claude") {
		t.Fatalf("task must carry the link name, got %+v", got)
	}
	// the list shows both links with full addresses and last use
	_, m = adminDo(t, a, "GET", "/admin/links", "")
	ls := m["links"].([]any)
	if len(ls) != 2 || ls[0].(map[string]any)["main"] != true {
		t.Fatalf("links list: %v", ls)
	}
	cl := ls[1].(map[string]any)
	if cl["name"] != "Claude" || cl["last_seen"].(float64) == 0 || cl["expires"].(float64) == 0 || !strings.Contains(fmt.Sprint(cl["local_url"]), ct) {
		t.Fatalf("claude link row: %v", cl)
	}
	// revoke: that link stops, ends its running job, the main link and others are untouched
	id := cl["id"].(string)
	if code, m := adminDo(t, a, "POST", "/admin/link/revoke", fmt.Sprintf(`{"id":%q}`, id)); code != 200 {
		t.Fatalf("revoke: %d %v", code, m)
	}
	if c, _ := mcpPost(t, srv.URL+"/s/"+ct+"/mcp", list); c != 404 {
		t.Fatalf("revoked link must 404, got %d", c)
	}
	if tk, _ := a.store.Get(got.ID); tk.State != "ended" {
		t.Fatalf("revoking must end that link's jobs, state=%s", tk.State)
	}
	if c, _ := mcpPost(t, srv.URL+"/s/"+a.cfg().Token+"/mcp", list); c != 200 {
		t.Fatal("main link must survive revoking another")
	}
	if code, _ := adminDo(t, a, "POST", "/admin/link/revoke", `{"id":"main"}`); code != 400 {
		t.Fatalf("main link is not revoked this way, got %d", code)
	}
}

func TestLinkExpiry(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	srv := httptest.NewServer(a.publicMux())
	defer srv.Close()
	adminDo(t, a, "POST", "/admin/link/new", `{"name":"Guest","hours":1}`)
	tok := linkTokenByName(t, a, "Guest")
	_ = a.updateConfig(func(c *Config) {
		for i := range c.Links {
			c.Links[i].Expires = time.Now().Add(-time.Minute).Unix()
		}
	})
	if c, _ := mcpPost(t, srv.URL+"/s/"+tok+"/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); c != 404 {
		t.Fatalf("expired link must stop working, got %d", c)
	}
	_, m := adminDo(t, a, "GET", "/admin/links", "")
	row := m["links"].([]any)[1].(map[string]any)
	if row["expired"] != true {
		t.Fatalf("expired link must be marked: %v", row)
	}
}

func TestLinkRules(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	for _, b := range []string{`{"name":""}`, `{"name":"   "}`, `{"name":"x","hours":-1}`, `{"name":"x","hours":99999}`, `{"name":"` + strings.Repeat("n", 41) + `"}`} {
		if code, _ := adminDo(t, a, "POST", "/admin/link/new", b); code != 400 {
			t.Errorf("%s should be rejected, got %d", b, code)
		}
	}
	if len(a.cfg().Links) != 0 {
		t.Fatal("rejected requests must not create links")
	}
	// never expires when no time is given
	adminDo(t, a, "POST", "/admin/link/new", `{"name":"Always"}`)
	if l := a.cfg().Links[0]; l.Expires != 0 {
		t.Fatalf("no time means no expiry, got %d", l.Expires)
	}
	// forged header cannot name a link
	srv := httptest.NewServer(a.publicMux())
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/s/"+a.cfg().Token+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("X-Mirror-Link", "Forged")
	r := httptest.NewRecorder()
	a.publicMux().ServeHTTP(r, req)
	if got := clientLabel(req); !strings.HasPrefix(got, mainLinkName) {
		t.Fatalf("link name must come from the secret, got %q", got)
	}
}

func TestLinkNeedsPCBoxWhenHardened(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.c.Hardened = true
	code, m := adminDo(t, a, "POST", "/admin/link/new", `{"name":"Claude","hours":1}`)
	if code != 202 || m["needs_confirmation"] != true {
		t.Fatalf("a new link gives access, so it needs the PC box: %d %v", code, m)
	}
	if len(a.cfg().Links) != 0 {
		t.Fatal("nothing may be created before the owner says Yes")
	}
	p := a.store.Pending()
	if len(p) != 1 || !strings.Contains(p[0].Summary, "AI link") {
		t.Fatalf("pending: %+v", p)
	}
	if err := a.store.Decide(p[0].ID, "", true, true); err != nil {
		t.Fatal(err)
	}
	if len(a.cfg().Links) != 1 {
		t.Fatal("link must exist after Yes")
	}
	// removing is instant and never asks
	id := a.cfg().Links[0].ID
	if code, _ := adminDo(t, a, "POST", "/admin/link/revoke", fmt.Sprintf(`{"id":%q}`, id)); code != 200 || len(a.cfg().Links) != 0 {
		t.Fatalf("revoke must be instant, code %d", code)
	}
}

func TestLinkSecretsAreRedacted(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	adminDo(t, a, "POST", "/admin/link/new", `{"name":"Claude"}`)
	tok := linkTokenByName(t, a, "Claude")
	got := a.redactTokens("curl /s/" + tok + "/mcp and /s/" + a.cfg().Token + "/mcp")
	if strings.Contains(got, tok) || strings.Contains(got, a.cfg().Token) {
		t.Fatalf("secrets leaked: %s", got)
	}
	res := map[string]any{"output": "x " + tok + " y"}
	a.redactAll(res)
	if strings.Contains(fmt.Sprint(res), tok) {
		t.Fatalf("tool output leaked a link secret: %v", res)
	}
}

func TestLinkConnectedNotice(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	count := func() int {
		n := 0
		for _, e := range a.audit.Tail(200) {
			if e.Kind == "link.connected" {
				n++
			}
		}
		return n
	}
	a.touchLink("main")
	a.touchLink("main") // same spell: no second notice
	if count() != 1 {
		t.Fatalf("want one connect notice, got %d", count())
	}
	a.linkMu.Lock()
	a.linkSeen["main"] -= 3600 // quiet for an hour, then back
	a.linkMu.Unlock()
	a.touchLink("main")
	if count() != 2 {
		t.Fatalf("want a notice when an app comes back, got %d", count())
	}
}
