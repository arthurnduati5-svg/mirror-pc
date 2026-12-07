package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ---- Guardian side ----------------------------------------------------------------------------
//
// In hardened mode the Guardian (elevated, holds every secret and every approval) never touches
// your files itself. It sends jobs to a Worker that runs with ordinary user rights.

type Job struct {
	ID        string         `json:"id"`
	Op        string         `json:"op"`
	Task      *Task          `json:"task,omitempty"`
	Args      map[string]any `json:"args,omitempty"`
	Pol       PolSnap        `json:"pol"`
	Deadline  int64          `json:"deadline"`
	cancelled bool
}

type JobResult struct {
	ID     string         `json:"id"`
	OK     bool           `json:"ok"`
	Result map[string]any `json:"result,omitempty"`
	Error  string         `json:"error,omitempty"`
}

type Remote struct {
	a           *App
	key         string
	mu          sync.Mutex
	q           []*Job
	sig         chan struct{}
	pending     map[string]chan JobResult
	lastPoll    time.Time
	lastStart   time.Time
	StartWorker func()
	wait        time.Duration // how long a call waits for the worker to appear
}

func newRemote(a *App) *Remote {
	return &Remote{a: a, key: newToken(24), sig: make(chan struct{}), pending: map[string]chan JobResult{}}
}

func (r *Remote) signal() {
	r.mu.Lock()
	close(r.sig)
	r.sig = make(chan struct{})
	r.mu.Unlock()
}

func (r *Remote) Alive() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Since(r.lastPoll) < 45*time.Second
}

func opTimeout(op string, args map[string]any) time.Duration {
	switch op {
	case "run", "run_result":
		return runWait + 40*time.Second
	case "undo", "end_info", "purge":
		return 5 * time.Minute
	case "notify", "ping":
		return 10 * time.Second
	case "procs", "kill_proc", "jobs", "kill_job", "kill_jobs":
		return 20 * time.Second
	}
	return 90 * time.Second
}

var errNoWorker = fmt.Errorf("the helper that works on the PC is not running. It starts when the owner signs in; if they are signed in, ask them to open the Mirror dashboard and press Start")

func (r *Remote) ensureWorker(op string) error {
	if r.Alive() {
		return nil
	}
	if op == "notify" || op == "ping" {
		return errNoWorker
	}
	r.mu.Lock()
	canStart := time.Since(r.lastStart) > 15*time.Second && r.StartWorker != nil
	if canStart {
		r.lastStart = time.Now()
	}
	r.mu.Unlock()
	if canStart {
		go r.StartWorker()
	}
	wait := r.wait
	if wait == 0 {
		wait = 25 * time.Second
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if r.Alive() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errNoWorker
}

func (r *Remote) Exec(op string, t *Task, args map[string]any, ps PolSnap) (map[string]any, error) {
	if err := r.ensureWorker(op); err != nil {
		return nil, err
	}
	timeout := opTimeout(op, args)
	job := &Job{ID: newToken(6), Op: op, Task: t, Args: args, Pol: ps, Deadline: time.Now().Add(timeout).Unix()}
	ch := make(chan JobResult, 1)
	r.mu.Lock()
	r.pending[job.ID] = ch
	r.q = append(r.q, job)
	r.mu.Unlock()
	r.signal()
	select {
	case res := <-ch:
		if !res.OK {
			return nil, fmt.Errorf("%s", res.Error)
		}
		if res.Result == nil {
			res.Result = map[string]any{}
		}
		return res.Result, nil
	case <-time.After(timeout):
		r.mu.Lock()
		job.cancelled = true
		delete(r.pending, job.ID)
		r.mu.Unlock()
		return nil, fmt.Errorf("the PC helper did not answer in time, so nothing was changed by this call. Try again")
	}
}

func (r *Remote) auth(req *http.Request) bool {
	return subtle.ConstantTimeCompare([]byte(req.Header.Get("X-Mirror-Worker")), []byte(r.key)) == 1
}

func (r *Remote) next() *Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastPoll = time.Now()
	for len(r.q) > 0 {
		j := r.q[0]
		r.q = r.q[1:]
		if j.cancelled || time.Now().Unix() > j.Deadline {
			continue
		}
		return j
	}
	return nil
}

var reQuickHost = regexp.MustCompile(`^https://[a-z0-9-]+\.trycloudflare\.com$`)
var reTailnetHost = regexp.MustCompile(`^https://[a-z0-9][a-z0-9-]*\.[a-z0-9-]+\.ts\.net$`)

// workerMux is the private channel the Worker uses (loopback only).
func (r *Remote) workerMux() *http.ServeMux {
	m := http.NewServeMux()
	guard := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, q *http.Request) {
			if !r.auth(q) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			h(w, q)
		}
	}
	m.HandleFunc("POST /w/next", guard(func(w http.ResponseWriter, q *http.Request) {
		deadline := time.Now().Add(25 * time.Second)
		for time.Now().Before(deadline) {
			if j := r.next(); j != nil {
				writeJSON(w, 200, j)
				return
			}
			r.mu.Lock()
			sig := r.sig
			r.mu.Unlock()
			select {
			case <-sig:
			case <-time.After(1 * time.Second):
			case <-q.Context().Done():
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	m.HandleFunc("POST /w/result", guard(func(w http.ResponseWriter, q *http.Request) {
		var res JobResult
		if err := json.NewDecoder(http.MaxBytesReader(w, q.Body, 64<<20)).Decode(&res); err != nil {
			http.Error(w, "bad", 400)
			return
		}
		r.mu.Lock()
		ch := r.pending[res.ID]
		delete(r.pending, res.ID)
		r.mu.Unlock()
		if ch != nil {
			ch <- res
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	m.HandleFunc("GET /w/tunnel", guard(func(w http.ResponseWriter, q *http.Request) {
		c := r.a.cfg()
		writeJSON(w, 200, tunnelCfg{Mode: c.Tunnel, Token: c.TunnelToken, APIAddr: c.APIAddr, AdminAddr: c.AdminAddr, PublicURL: c.PublicURL, Cloudflared: c.Cloudflared, Kick: int(r.a.tunnelKick.Load())})
	}))
	m.HandleFunc("POST /w/tunnelstate", guard(func(w http.ResponseWriter, q *http.Request) {
		var s struct{ URL, Status string }
		_ = json.NewDecoder(http.MaxBytesReader(w, q.Body, 4096)).Decode(&s)
		u := ""
		if reQuickHost.MatchString(s.URL) { // never accept an arbitrary URL from the worker
			u = s.URL
		} else if s.URL != "" && s.URL == r.a.cfg().PublicURL {
			u = s.URL
		} else if s.URL != "" && r.a.cfg().Tunnel == "tailscale" && tailnetURLOK(s.URL) {
			u = s.URL
		} else if s.URL != "" {
			r.a.audit.Log("tunnel.url-rejected", map[string]any{"mode": r.a.cfg().Tunnel})
		}
		r.a.setPublicURL(u, truncate(s.Status, 200))
		w.WriteHeader(http.StatusNoContent)
	}))
	return m
}

// writeWorkerKey publishes the (low value) key the worker needs to talk to the Guardian.
func (r *Remote) writeWorkerKey(dir string) (string, error) {
	pub := filepath.Join(dir, "pub")
	if err := os.MkdirAll(pub, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(pub, "worker.key")
	return p, os.WriteFile(p, []byte(r.key), 0o644)
}

// startWorkerWindows asks Task Scheduler to start the user-level worker task.
func startWorkerTask() {
	if runtime.GOOS != "windows" {
		return
	}
	c := quietCommand("schtasks", "/Run", "/TN", "MirrorWorker")
	_ = c.Run()
}

// ---- Worker side ------------------------------------------------------------------------------

func workerDataDir() string {
	if d := os.Getenv("MIRROR_WORKER_HOME"); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "Mirror", "worker")
		}
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "share", "mirror-worker")
}

func readKey(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func workerPost(client *http.Client, base, key, path string, body any) (*http.Response, error) {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest("POST", base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Mirror-Worker", key)
	req.Header.Set("Content-Type", "application/json")
	return client.Do(req)
}

// RunWorker polls the Guardian for jobs and executes them with this process's (user) rights.
func RunWorker(ctx context.Context, base, keyFile string, local *Local) {
	client := &http.Client{Timeout: 40 * time.Second}
	go local.bk.Purge(14)
	for ctx.Err() == nil {
		key := readKey(keyFile)
		resp, err := workerPost(client, base, key, "/w/next", nil)
		if err != nil || resp.StatusCode == http.StatusUnauthorized {
			if resp != nil {
				resp.Body.Close()
			}
			sleepCtx(ctx, 2*time.Second)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		var job Job
		err = json.NewDecoder(resp.Body).Decode(&job)
		resp.Body.Close()
		if err != nil || time.Now().Unix() > job.Deadline {
			continue
		}
		go func(j Job) {
			res := JobResult{ID: j.ID}
			func() {
				defer func() {
					if p := recover(); p != nil {
						res.OK, res.Error = false, fmt.Sprint("internal error: ", p)
					}
				}()
				out, err := local.Exec(j.Op, j.Task, j.Args, j.Pol)
				if err != nil {
					res.Error = err.Error()
				} else {
					res.OK, res.Result = true, out
				}
			}()
			if r, err := workerPost(client, base, readKey(keyFile), "/w/result", res); err == nil {
				r.Body.Close()
			}
		}(job)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// RunWorkerTunnel keeps the public tunnel alive from the user-level worker (the tunnel never runs elevated).
func RunWorkerTunnel(ctx context.Context, base, keyFile string) {
	client := &http.Client{Timeout: 10 * time.Second}
	var last tunnelCfg
	get := func() tunnelCfg {
		req, _ := http.NewRequest("GET", base+"/w/tunnel", nil)
		req.Header.Set("X-Mirror-Worker", readKey(keyFile))
		if resp, err := client.Do(req); err == nil {
			defer resp.Body.Close()
			var c tunnelCfg
			if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&c) == nil {
				last = c
			}
		}
		return last
	}
	report := func(url, status string) {
		if r, err := workerPost(client, base, readKey(keyFile), "/w/tunnelstate", map[string]string{"URL": url, "Status": status}); err == nil {
			r.Body.Close()
		}
	}
	exe, _ := os.Executable()
	runTunnelLoop(ctx, get, report, []string{filepath.Dir(exe), workerDataDir()})
}
