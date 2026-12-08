package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		cur, cand string
		want      bool
	}{{"0.6.0", "0.6.1", true}, {"0.6.0", "v0.7.0", true}, {"0.6.9", "0.7.0", true}, {"0.6.0", "0.6.0", false}, {"0.6.1", "0.6.0", false},
		{"0.6.0", "1.0.0", true}, {"0.6.0", "latest", false}, {"0.6.0", "", false}, {"0.6.0", "0.6", false}, {"0.6.0", "0.6.x", false}} {
		if g := newerVersion(c.cur, c.cand); g != c.want {
			t.Errorf("%s -> %s: got %v", c.cur, c.cand, g)
		}
	}
}

func keypair(t *testing.T) (string, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(pub), priv
}

func TestVerifySig(t *testing.T) {
	pub, priv := keypair(t)
	data := []byte("bundle bytes")
	sig := signBundle(priv, data)
	if err := verifySig(pub, data, sig); err != nil {
		t.Fatal(err)
	}
	if verifySig(pub, []byte("tampered"), sig) == nil {
		t.Fatal("tampered bundle must fail")
	}
	other, _ := keypair(t)
	if verifySig(other, data, sig) == nil {
		t.Fatal("a different key must fail")
	}
	for _, bad := range []string{"", "zz", sig[:20]} {
		if verifySig(pub, data, bad) == nil {
			t.Fatalf("bad signature %q accepted", bad)
		}
	}
	if verifySig("", data, sig) == nil || verifySig("abcd", data, sig) == nil {
		t.Fatal("missing or short key must fail")
	}
}

func relJSON(tag, repo string, pre bool) []byte {
	base := "https://github.com/" + repo + "/releases/download/" + tag + "/"
	b, _ := json.Marshal(map[string]any{"tag_name": tag, "body": "Faster Live page", "prerelease": pre, "assets": []map[string]string{
		{"name": "mirror-bundle.zip", "browser_download_url": base + "mirror-bundle.zip"},
		{"name": "mirror-bundle.zip.sig", "browser_download_url": base + "mirror-bundle.zip.sig"}}})
	return b
}

func TestParseLatest(t *testing.T) {
	r, err := parseLatest(relJSON("v0.6.1", "me/rel", false), "me/rel")
	if err != nil || r.Version != "0.6.1" || r.Notes != "Faster Live page" {
		t.Fatalf("%v %+v", err, r)
	}
	if _, err := parseLatest(relJSON("v0.6.1", "me/rel", true), "me/rel"); err == nil {
		t.Fatal("pre-release must be ignored")
	}
	if _, err := parseLatest(relJSON("v0.6.1", "evil/rel", false), "me/rel"); err == nil {
		t.Fatal("another repository's files must be refused")
	}
	if _, err := parseLatest(relJSON("nightly", "me/rel", false), "me/rel"); err == nil {
		t.Fatal("a non-version tag must be refused")
	}
	if _, err := parseLatest([]byte(`{"tag_name":"v1.0.0","assets":[]}`), "me/rel"); err == nil {
		t.Fatal("missing assets must be refused")
	}
	for _, u := range []string{"http://github.com/me/rel/releases/download/v1/x", "https://evil.com/me/rel/releases/download/v1/x", "https://user@github.com/me/rel/releases/download/v1/x", "https://github.com/me/rel/archive/x.zip"} {
		if assetURLOK("me/rel", u) {
			t.Errorf("accepted %s", u)
		}
	}
}

func TestUpdDue(t *testing.T) {
	loc := time.UTC
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	cases := []struct {
		name      string
		now, last time.Time
		want      bool
	}{
		{"before the slot", at(8, 4, 29), at(7, 4, 31), false},
		{"at the slot", at(8, 4, 30), at(7, 4, 31), true},
		{"already checked today", at(8, 9, 0), at(8, 4, 31), false},
		{"PC was asleep, woke at 9", at(8, 9, 0), at(7, 4, 31), true},
		{"never checked", at(8, 5, 0), time.Time{}, true},
		{"missed two days", at(10, 12, 0), at(7, 4, 31), true},
	}
	for _, c := range cases {
		if g := updDue(c.now, c.last, 4, 30); g != c.want {
			t.Errorf("%s: got %v", c.name, g)
		}
	}
}

// harness: an app with an updater that talks to a fake GitHub
type fakeGH struct {
	rel  []byte
	zip  []byte
	sig  string
	hits int
}

func newUpd(t *testing.T, hardened bool) (*App, *updater, *fakeGH, ed25519.PrivateKey) {
	a, _, _, _ := newTestApp(t)
	pub, priv := keypair(t)
	_ = a.updateConfig(func(c *Config) {
		c.Hardened = hardened
		c.Update = &UpdateCfg{Repo: "me/rel", PubKey: pub, Auto: true}
	})
	g := &fakeGH{rel: relJSON("v9.9.9", "me/rel", false), zip: []byte("PK-fake-bundle")}
	g.sig = signBundle(priv, g.zip)
	u := a.updaterRef()
	u.get = func(ctx context.Context, raw string, max int64) ([]byte, error) {
		g.hits++
		switch {
		case strings.HasSuffix(raw, "/releases/latest"):
			return g.rel, nil
		case strings.HasSuffix(raw, ".zip.sig"):
			return []byte(g.sig), nil
		case strings.HasSuffix(raw, ".zip"):
			return g.zip, nil
		}
		return nil, errors.New("unexpected " + raw)
	}
	return a, u, g, priv
}

func TestCheckStagesSignedBuild(t *testing.T) {
	_, u, _, _ := newUpd(t, true)
	st := u.Check(context.Background())
	if st.Status != "ready" || st.StagedVer != "9.9.9" || st.StagedSHA == "" {
		t.Fatalf("%+v", st)
	}
	if _, err := os.Stat(st.Staged); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Staged + ".sig"); err != nil {
		t.Fatal("the signature must be kept next to the bundle")
	}
	// a second look does not download again
	st2 := u.Check(context.Background())
	if st2.Status != "ready" {
		t.Fatalf("%+v", st2)
	}
}

func TestCheckRefusesUnsigned(t *testing.T) {
	a, u, g, _ := newUpd(t, true)
	_, other := keypair(t)
	g.sig = signBundle(other, g.zip) // signed by somebody else
	st := u.Check(context.Background())
	if st.Status != "error" || st.Staged != "" || !strings.Contains(st.Error, "not from you") {
		t.Fatalf("%+v", st)
	}
	refused := false
	for _, e := range a.audit.Tail(50) {
		if e.Kind == "update.refused" {
			refused = true
		}
	}
	if !refused {
		t.Fatal("a refused update must be in the log")
	}
	g.zip = []byte("PK-changed") // tampered after signing
	if st := u.Check(context.Background()); st.Staged != "" {
		t.Fatalf("tampered build staged: %+v", st)
	}
}

func TestCheckCurrentAndNotSetUp(t *testing.T) {
	_, u, g, _ := newUpd(t, true)
	g.rel = relJSON("v"+version, "me/rel", false)
	if st := u.Check(context.Background()); st.Status != "current" {
		t.Fatalf("%+v", st)
	}
	g.rel = relJSON("v0.0.1", "me/rel", false)
	if st := u.Check(context.Background()); st.Status != "current" || st.Staged != "" {
		t.Fatalf("an older release must never be installed: %+v", st)
	}
	a2, u2, _, _ := newUpd(t, true)
	_ = a2.updateConfig(func(c *Config) { c.Update = nil })
	if st := u2.Check(context.Background()); st.Status != "not-set-up" {
		t.Fatalf("%+v", st)
	}
}

func TestInstallWaitsWhileOwnerIsAtThePC(t *testing.T) {
	_, u, _, _ := newUpd(t, true)
	var launched []UpdState
	u.launch = func(st UpdState) error { launched = append(launched, st); return nil }
	u.Check(context.Background())
	u.input = func() (time.Duration, bool) { return 2 * time.Minute, true } // typed two minutes ago
	if _, err := u.Install(false); err == nil || err.Error() != "busy" || len(launched) != 0 {
		t.Fatalf("an automatic install must wait while the owner is working: %v", err)
	}
	u.input = func() (time.Duration, bool) { return 11 * time.Minute, true }
	if _, err := u.Install(false); err != nil || len(launched) != 1 {
		t.Fatalf("must install once the PC has been still: %v", err)
	}
	// the owner's own button always goes ahead
	_, u2, _, _ := newUpd(t, true)
	u2.launch = func(st UpdState) error { launched = append(launched, st); return nil }
	u2.Check(context.Background())
	u2.input = func() (time.Duration, bool) { return 0, true }
	if _, err := u2.Install(true); err != nil || len(launched) != 2 {
		t.Fatalf("the button must not wait: %v", err)
	}
}

func TestInstallRules(t *testing.T) {
	a, u, _, _ := newUpd(t, true)
	var launched []UpdState
	u.launch = func(st UpdState) error { launched = append(launched, st); return nil }
	if _, err := u.Install(true); err == nil {
		t.Fatal("nothing staged yet")
	}
	u.Check(context.Background())
	// a job is running: the automatic install waits, the owner's button does not
	a.store.NewTask("busy", []string{t.TempDir()}, false, 5, "x")
	if _, err := u.Install(false); err == nil || err.Error() != "busy" || len(launched) != 0 {
		t.Fatalf("must wait for idle: %v", err)
	}
	for _, tk := range a.store.Tasks() {
		_, _ = a.store.EndForClient("x", "done"), tk
	}
	a.store.EndForClient("x", "done")
	st, err := u.Install(false)
	if err != nil || len(launched) != 1 || st.Status != "installing" {
		t.Fatalf("%v %+v", err, st)
	}
	// tampered on disk after staging: refused
	_, u2, _, _ := newUpd(t, true)
	u2.launch = func(UpdState) error { t.Fatal("must not launch"); return nil }
	s2 := u2.Check(context.Background())
	if err := os.WriteFile(s2.Staged, []byte("PK-evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := u2.Install(true); err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Fatalf("%v", err)
	}
	// standard mode never installs by itself
	_, u3, _, _ := newUpd(t, false)
	u3.launch = func(UpdState) error { t.Fatal("must not launch in standard mode"); return nil }
	u3.Check(context.Background())
	if _, err := u3.Install(true); err == nil {
		t.Fatal("standard mode must not auto-install")
	}
}

func TestFinishPending(t *testing.T) {
	for _, c := range []struct {
		name, json, status string
	}{
		{"ok", `{"ok":true,"version":"` + version + `"}`, "applied"},
		{"rolled back", `{"ok":false,"version":"9.9.9","error":"self-check failed","rolled_back":true}`, "rolled-back"},
		{"other failure", `{"ok":false,"version":"9.9.9","error":"disk full"}`, "error"},
	} {
		_, u, _, _ := newUpd(t, true)
		os.MkdirAll(filepath.Join(dataDir(), "updates"), 0o700)
		os.WriteFile(filepath.Join(dataDir(), "updates", "result.json"), []byte(c.json), 0o600)
		u.load()
		if st := u.State(); st.Status != c.status {
			t.Errorf("%s: got %s", c.name, st.Status)
		}
		if _, err := os.Stat(filepath.Join(dataDir(), "updates", "result.json")); err == nil {
			t.Errorf("%s: result not consumed", c.name)
		}
	}
	// a rolled-back version is not tried again
	_, u, g, _ := newUpd(t, true)
	os.MkdirAll(filepath.Join(dataDir(), "updates"), 0o700)
	os.WriteFile(filepath.Join(dataDir(), "updates", "result.json"), []byte(`{"ok":false,"version":"9.9.9","error":"x","rolled_back":true}`), 0o600)
	u.load()
	hitsBefore := g.hits
	st := u.Check(context.Background())
	if st.Status != "rolled-back" || st.Staged != "" || g.hits-hitsBefore != 1 {
		t.Fatalf("must skip a version that failed here: %+v, downloads %d", st, g.hits-hitsBefore)
	}
}

func TestTickSchedule(t *testing.T) {
	_, u, _, _ := newUpd(t, true)
	loc := time.UTC
	now := time.Date(2026, 12, 8, 4, 29, 0, 0, loc)
	u.now = func() time.Time { return now }
	var launched int
	u.launch = func(UpdState) error { launched++; return nil }
	u.Tick(context.Background())
	if u.State().Checked != 0 || launched != 0 {
		t.Fatal("nothing should happen before 4:30")
	}
	now = time.Date(2026, 12, 8, 4, 31, 0, 0, loc)
	u.Tick(context.Background())
	if launched != 1 {
		t.Fatalf("expected one install at 4:31, got %d", launched)
	}
	u.Tick(context.Background()) // status is "installing": must not start another
	if launched != 1 {
		t.Fatalf("double install: %d", launched)
	}
	// owner switched automatic installs off: it checks and waits
	_, u2, _, _ := newUpd(t, true)
	u2.a.updateConfig(func(c *Config) { n := *c.Update; n.Auto = false; c.Update = &n })
	u2.now = func() time.Time { return time.Date(2026, 12, 8, 5, 0, 0, 0, loc) }
	u2.launch = func(UpdState) error { t.Fatal("auto is off"); return nil }
	u2.Tick(context.Background())
	if u2.State().Status != "ready" {
		t.Fatalf("%+v", u2.State())
	}
}

func TestApplyScriptShape(t *testing.T) {
	s := applyScript(applyParams{Zip: `C:\P D\it's\b.zip`, SHA: "abc", Version: "9.9.9", App: `C:\Program Files\Mirror`, Data: `C:\ProgramData\Mirror`, Home: `C:\Users\O'Neil`, User: "O'Neil"})
	for _, want := range []string{"'C:\\P D\\it''s\\b.zip'", "'O''Neil'", "Healthy $ver", "Copy-Item $f.FullName -Destination $app", "Disable-ScheduledTask", "Enable-ScheduledTask", "Start-ScheduledTask -TaskName 'MirrorGuardian'", "rolled_back", "MirrorInstallOK", "$want"} {
		if !strings.Contains(s, want) {
			t.Errorf("script is missing %q", want)
		}
	}
	if strings.Contains(s, "Remove-Item $app") || strings.Contains(s, "-Recurse -Force $data") {
		t.Fatal("the apply script must never delete the program or data folder")
	}
	if enc := psEncoded("A"); enc != "QQA=" {
		t.Fatalf("encoding: %s", enc)
	}
}

func TestUpdateSettingsAreGuarded(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	_ = a.updateConfig(func(c *Config) { c.Hardened = true })
	// pointing updates at a different repository or key is a trust change: it needs a Yes on the PC
	code, m := adminDo(t, a, "POST", "/admin/update/settings", `{"repo":"me/rel"}`)
	if code != 202 || m["needs_confirmation"] != true {
		t.Fatalf("repo change must ask: %d %v", code, m)
	}
	if a.cfg().Update != nil && a.cfg().Update.Repo != "" {
		t.Fatal("repo changed without a Yes")
	}
	if code, _ := adminDo(t, a, "POST", "/admin/update/settings", `{"repo":"not a repo"}`); code != 400 {
		t.Fatalf("bad repo: %d", code)
	}
	if code, _ := adminDo(t, a, "POST", "/admin/update/settings", `{"pubkey":"abcd"}`); code != 400 {
		t.Fatalf("bad key: %d", code)
	}
	// turning automatic installs off narrows access: no box
	_ = a.updateConfig(func(c *Config) { c.Update = &UpdateCfg{Repo: "me/rel", Auto: true} })
	if code, _ := adminDo(t, a, "POST", "/admin/update/settings", `{"auto":false}`); code != 200 || a.cfg().updateCfg().Auto {
		t.Fatalf("auto off: %d", code)
	}
	// ... and back on needs a Yes
	if code, m := adminDo(t, a, "POST", "/admin/update/settings", `{"auto":true}`); code != 202 || m["needs_confirmation"] != true {
		t.Fatalf("auto on must ask: %d %v", code, m)
	}
	if code, m := adminDo(t, a, "GET", "/admin/update", ""); code != 200 || m["repo"] != "me/rel" {
		t.Fatalf("%d %v", code, m)
	}
}
