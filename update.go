package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Daily self-update. The PC checks a GitHub release at 4:30 (or when it wakes up after missing that time), downloads the
// build, and installs it only if it carries a signature made with the key you pinned on this PC. If the new version fails
// its own self-check, the apply script puts the previous version back. A new version never widens what the AI may do:
// all access settings stay as they are, and anything that gives more access still needs a Yes on the PC.

type UpdateCfg struct {
	Repo   string `json:"repo,omitempty"`   // owner/name of the GitHub repository that publishes releases
	PubKey string `json:"pubkey,omitempty"` // hex ed25519 public key: only builds signed by it are installed
	Auto   bool   `json:"auto,omitempty"`   // install by itself at the daily time (off until you turn it on; checking and the Install now button work either way)
	Hour   *int   `json:"hour,omitempty"`   // default 4
	Min    *int   `json:"min,omitempty"`    // default 30
}

func (c *Config) updateCfg() UpdateCfg {
	u := UpdateCfg{}
	if c.Update != nil {
		u = *c.Update
	}
	h, m := 4, 30
	if u.Hour != nil && *u.Hour >= 0 && *u.Hour < 24 {
		h = *u.Hour
	}
	if u.Min != nil && *u.Min >= 0 && *u.Min < 60 {
		m = *u.Min
	}
	u.Hour, u.Min = &h, &m
	return u
}

var reRepo = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}/[A-Za-z0-9._-]{1,100}$`)

// UpdState is what the dashboard shows. It lives in update.json in Mirror's private data folder.
type UpdState struct {
	Current    string `json:"current"`
	Latest     string `json:"latest,omitempty"`
	Notes      string `json:"notes,omitempty"`
	Checked    int64  `json:"checked,omitempty"`   // last successful look at GitHub
	Attempted  int64  `json:"attempted,omitempty"` // last time an install was started
	Staged     string `json:"staged,omitempty"`    // path of a downloaded, signature-checked bundle
	StagedVer  string `json:"staged_ver,omitempty"`
	StagedSHA  string `json:"staged_sha,omitempty"`
	Status     string `json:"status"` // current | available | ready | installing | applied | rolled-back | error | not-set-up
	Error      string `json:"error,omitempty"`
	BadVersion string `json:"bad_version,omitempty"` // a version that failed its self-check; not tried again
}

// ---- pure helpers (tested) ---------------------------------------------------------------------

func verParts(v string) ([3]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	p := strings.SplitN(v, ".", 3)
	var out [3]int
	if len(p) != 3 {
		return out, false
	}
	for i, x := range p {
		x = strings.SplitN(x, "-", 2)[0]
		n, err := strconv.Atoi(x)
		if err != nil || n < 0 || n > 100000 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// newerVersion reports whether cand is strictly newer than cur. Anything that does not look like X.Y.Z is never newer.
func newerVersion(cur, cand string) bool {
	a, ok1 := verParts(cur)
	b, ok2 := verParts(cand)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if b[i] != a[i] {
			return b[i] > a[i]
		}
	}
	return false
}

// verifySig checks an ed25519 signature (hex) over the SHA-256 of the bundle, made with the pinned public key (hex).
func verifySig(pubHex string, bundle []byte, sigHex string) error {
	pub, err := hex.DecodeString(strings.TrimSpace(pubHex))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("no valid update key is set on this PC")
	}
	sig, err := hex.DecodeString(strings.TrimSpace(sigHex))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("the signature file is not valid")
	}
	sum := sha256.Sum256(bundle)
	if !ed25519.Verify(ed25519.PublicKey(pub), sum[:], sig) {
		return errors.New("the signature does not match your update key: this build is not from you")
	}
	return nil
}

func signBundle(priv ed25519.PrivateKey, bundle []byte) string {
	sum := sha256.Sum256(bundle)
	return hex.EncodeToString(ed25519.Sign(priv, sum[:]))
}

type release struct {
	Version string
	Notes   string
	ZipURL  string
	SigURL  string
}

var allowedAssetHosts = map[string]bool{
	"github.com": true, "objects.githubusercontent.com": true, "release-assets.githubusercontent.com": true,
}

// assetURLOK: only https downloads from GitHub, and only this repository's release files.
func assetURLOK(repo, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || !allowedAssetHosts[strings.ToLower(u.Hostname())] {
		return false
	}
	if strings.EqualFold(u.Hostname(), "github.com") {
		return strings.HasPrefix(strings.ToLower(u.Path), "/"+strings.ToLower(repo)+"/releases/download/")
	}
	return true // the CDN hosts are reached only through a redirect from the repository's own asset link
}

func parseLatest(body []byte, repo string) (release, error) {
	var j struct {
		Tag    string `json:"tag_name"`
		Body   string `json:"body"`
		Pre    bool   `json:"prerelease"`
		Draft  bool   `json:"draft"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &j); err != nil {
		return release{}, errors.New("GitHub's answer was not understood")
	}
	if j.Draft || j.Pre {
		return release{}, errors.New("the latest release is a draft or pre-release")
	}
	if _, ok := verParts(j.Tag); !ok {
		return release{}, errors.New("the latest release has no version like v0.6.1")
	}
	r := release{Version: strings.TrimPrefix(j.Tag, "v"), Notes: truncate(strings.TrimSpace(j.Body), 600)}
	for _, a := range j.Assets {
		switch a.Name {
		case "mirror-bundle.zip":
			r.ZipURL = a.URL
		case "mirror-bundle.zip.sig":
			r.SigURL = a.URL
		}
	}
	if r.ZipURL == "" || r.SigURL == "" {
		return r, errors.New("the release is missing mirror-bundle.zip or mirror-bundle.zip.sig")
	}
	if !assetURLOK(repo, r.ZipURL) || !assetURLOK(repo, r.SigURL) {
		return r, errors.New("the release points outside the repository, so it was ignored")
	}
	return r, nil
}

// updDue: the daily slot (hour:min local) has passed and nothing has been checked since it. This also catches a slot
// missed because the PC was asleep or off: the check happens as soon as it is awake again.
func updDue(now, lastChecked time.Time, hour, min int) bool {
	slot := time.Date(now.Year(), now.Month(), now.Day(), hour, min, 0, 0, now.Location())
	if now.Before(slot) {
		return false
	}
	return lastChecked.Before(slot)
}

// ---- the updater ---------------------------------------------------------------------------------

type updater struct {
	a      *App
	mu     sync.Mutex
	st     UpdState
	get    func(ctx context.Context, rawURL string, max int64) ([]byte, error) // replaced in tests
	launch func(st UpdState) error                                             // replaced in tests
	now    func() time.Time
	input  func() (time.Duration, bool) // time since the last key or mouse input; replaced in tests
	busy   bool
}

func (a *App) updaterRef() *updater {
	a.updOnce.Do(func() {
		a.upd = &updater{a: a, get: httpsGet, launch: launchApply, now: time.Now, input: inputIdleFor}
		a.upd.load()
	})
	return a.upd
}

func (u *updater) path() string { return filepath.Join(dataDir(), "update.json") }

func (u *updater) load() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if b, err := os.ReadFile(u.path()); err == nil {
		_ = json.Unmarshal(b, &u.st)
	}
	u.st.Current = version
	if u.st.Status == "" || u.st.Status == "installing" && u.st.Current == u.st.StagedVer {
		u.st.Status = "current"
	}
	u.finishPending()
}

// finishPending reads the apply script's result (written next to the bundle) the first time Mirror starts after an update.
func (u *updater) finishPending() {
	rp := filepath.Join(dataDir(), "updates", "result.json")
	b, err := os.ReadFile(rp)
	if err != nil {
		return
	}
	var r struct {
		OK         bool   `json:"ok"`
		Version    string `json:"version"`
		Error      string `json:"error"`
		RolledBack bool   `json:"rolled_back"`
	}
	if json.Unmarshal(b, &r) != nil {
		return
	}
	_ = os.Remove(rp)
	switch {
	case r.OK && r.Version == version:
		u.st.Status, u.st.Error, u.st.Staged, u.st.StagedVer, u.st.StagedSHA = "applied", "", "", "", ""
		u.a.audit.Log("update.applied", map[string]any{"version": version})
	case r.RolledBack:
		u.st.Status, u.st.Error, u.st.BadVersion = "rolled-back", truncate(r.Error, 300), r.Version
		u.a.audit.Log("update.rolled-back", map[string]any{"bad": r.Version, "error": truncate(r.Error, 200)})
	default:
		u.st.Status, u.st.Error = "error", truncate(r.Error, 300)
		u.a.audit.Log("update.failed", map[string]any{"error": truncate(r.Error, 200)})
	}
	u.save()
}

func (u *updater) save() {
	if b, err := json.MarshalIndent(u.st, "", "  "); err == nil {
		_ = atomicWrite(u.path(), b)
	}
}

func (u *updater) State() UpdState {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.st
}

func httpsGet(ctx context.Context, raw string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mirror-updater/"+version)
	req.Header.Set("Accept", "application/vnd.github+json, application/octet-stream")
	cl := &http.Client{Timeout: 4 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" || !allowedAssetHosts[strings.ToLower(r.URL.Hostname())] {
			return errors.New("redirect refused")
		}
		return nil
	}}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errors.New("the download is larger than expected, so it was refused")
	}
	return b, nil
}

// Check looks at GitHub and, if a newer signed build exists, downloads and stages it. It never installs.
func (u *updater) Check(ctx context.Context) UpdState {
	u.mu.Lock()
	if u.busy {
		st := u.st
		u.mu.Unlock()
		return st
	}
	u.busy = true
	u.mu.Unlock()
	defer func() { u.mu.Lock(); u.busy = false; u.mu.Unlock() }()

	cfg := u.a.cfg().updateCfg()
	fail := func(status, msg string) UpdState {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.st.Status, u.st.Error = status, msg
		u.save()
		return u.st
	}
	if cfg.Repo == "" || cfg.PubKey == "" {
		return fail("not-set-up", "Add the GitHub repository and your update key to turn on updates.")
	}
	if !reRepo.MatchString(cfg.Repo) {
		return fail("error", "The repository name is not valid. Use owner/name.")
	}
	body, err := u.get(ctx, "https://api.github.com/repos/"+cfg.Repo+"/releases/latest", 1<<20)
	if err != nil {
		return fail("error", "Could not reach GitHub: "+truncate(err.Error(), 160))
	}
	rel, err := parseLatest(body, cfg.Repo)
	if err != nil {
		return fail("error", err.Error())
	}
	u.mu.Lock()
	u.st.Checked, u.st.Latest, u.st.Notes, u.st.Error = u.now().Unix(), rel.Version, rel.Notes, ""
	cur := version
	bad := u.st.BadVersion
	if !newerVersion(cur, rel.Version) || rel.Version == bad {
		if rel.Version == bad {
			u.st.Status, u.st.Error = "rolled-back", "Version "+bad+" failed its self-check on this PC and was rolled back. Waiting for a newer one."
		} else {
			u.st.Status, u.st.Staged, u.st.StagedVer, u.st.StagedSHA = "current", "", "", ""
		}
		u.save()
		st := u.st
		u.mu.Unlock()
		return st
	}
	if u.st.StagedVer == rel.Version && u.st.Staged != "" {
		if _, err := os.Stat(u.st.Staged); err == nil {
			u.st.Status = "ready"
			u.save()
			st := u.st
			u.mu.Unlock()
			return st
		}
	}
	u.mu.Unlock()

	zip, err := u.get(ctx, rel.ZipURL, 64<<20)
	if err != nil {
		return fail("error", "Could not download the update: "+truncate(err.Error(), 160))
	}
	sig, err := u.get(ctx, rel.SigURL, 4096)
	if err != nil {
		return fail("error", "Could not download the signature: "+truncate(err.Error(), 160))
	}
	if err := verifySig(cfg.PubKey, zip, string(sig)); err != nil {
		u.a.audit.Log("update.refused", map[string]any{"version": rel.Version, "why": "signature"})
		return fail("error", "Update "+rel.Version+" was refused: "+err.Error()+".")
	}
	dir := filepath.Join(dataDir(), "updates", rel.Version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail("error", "Could not save the update: "+err.Error())
	}
	zp := filepath.Join(dir, "mirror-bundle.zip")
	if err := atomicWrite(zp, zip); err != nil {
		return fail("error", "Could not save the update: "+err.Error())
	}
	if err := atomicWrite(zp+".sig", sig); err != nil {
		return fail("error", "Could not save the update: "+err.Error())
	}
	sum := sha256.Sum256(zip)
	u.mu.Lock()
	u.st.Staged, u.st.StagedVer, u.st.StagedSHA, u.st.Status, u.st.Error = zp, rel.Version, hex.EncodeToString(sum[:]), "ready", ""
	u.save()
	st := u.st
	u.mu.Unlock()
	u.a.audit.Log("update.ready", map[string]any{"version": rel.Version})
	return st
}

// quietAfter is how long the keyboard and mouse must have been still before Mirror restarts by itself.
const quietAfter = 10 * time.Minute

// idle: no job is open or waiting and nobody is at the PC, so a restart interrupts nobody.
func (u *updater) idle() bool {
	for _, t := range u.a.store.Tasks() {
		if t.State == "active" || t.State == "pending" {
			return false
		}
	}
	if u.input != nil {
		if d, ok := u.input(); ok && d < quietAfter {
			return false
		}
	}
	return true
}

// Install starts the apply script for the staged build. force skips the idle check (the owner pressed the button).
func (u *updater) Install(force bool) (UpdState, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.st
	if st.Staged == "" || st.Status != "ready" {
		return st, errors.New("There is no update ready to install. Press Check now first.")
	}
	if !u.a.cfg().Hardened {
		return st, errors.New("Automatic install needs protected mode. Run the new installer instead.")
	}
	if !force && !u.idle() {
		return st, errors.New("busy")
	}
	if b, err := os.ReadFile(st.Staged); err != nil {
		return st, errors.New("The downloaded update is gone. Press Check now.")
	} else if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != st.StagedSHA {
		return st, errors.New("The downloaded update changed on disk, so it was refused. Press Check now.")
	} else if err := verifySig(u.a.cfg().updateCfg().PubKey, b, readSigFor(st)); err != nil {
		return st, errors.New("The update no longer matches your key: " + err.Error())
	}
	u.st.Status, u.st.Attempted = "installing", u.now().Unix()
	u.save()
	if err := u.launch(u.st); err != nil {
		u.st.Status, u.st.Error = "error", "Could not start the installer: "+truncate(err.Error(), 160)
		u.save()
		return u.st, errors.New(u.st.Error)
	}
	u.a.audit.Log("update.install", map[string]any{"version": st.StagedVer, "forced": force})
	return u.st, nil
}

func readSigFor(st UpdState) string {
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(st.Staged), "mirror-bundle.zip.sig"))
	return string(b)
}

// Tick runs about every 5 minutes: look once a day (catching up after sleep), and install when nothing is running.
func (u *updater) Tick(ctx context.Context) {
	cfg := u.a.cfg().updateCfg()
	if cfg.Repo == "" || cfg.PubKey == "" {
		return
	}
	st := u.State()
	now := u.now()
	if st.Status == "installing" {
		if now.Unix()-st.Attempted > 15*60 { // the installer never reported back
			u.mu.Lock()
			u.st.Status, u.st.Error = "error", "The installer did not finish. Open Health and press Repair, or run the installer by hand."
			u.save()
			u.mu.Unlock()
		}
		return
	}
	if updDue(now, time.Unix(st.Checked, 0), *cfg.Hour, *cfg.Min) || st.Status == "error" && now.Unix()-st.Checked > 3600 {
		st = u.Check(ctx)
	}
	if !cfg.Auto || st.Status != "ready" {
		return
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), *cfg.Hour, *cfg.Min, 0, 0, now.Location())
	if now.Before(slot) || time.Unix(st.Attempted, 0).After(slot) { // not yet, or already tried since today's slot
		return
	}
	if _, err := u.Install(false); err != nil && err.Error() != "busy" {
		log.Printf("update install: %v", err)
	}
}

func (a *App) runUpdater(ctx context.Context) {
	u := a.updaterRef()
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	n := 0
	for {
		if n%12 == 0 { // about once an hour: refresh the privacy-safe review file the AI can read
			a.writeReview()
		}
		n++
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			u.Tick(ctx)
		}
	}
}
