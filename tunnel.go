package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var reQuickURL = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

type tunnelCfg struct {
	Mode        string `json:"mode"`
	Token       string `json:"token"`
	APIAddr     string `json:"api_addr"`
	AdminAddr   string `json:"admin_addr"`
	PublicURL   string `json:"public_url"`
	Cloudflared string `json:"cloudflared"`
	Kick        int    `json:"kick,omitempty"` // bumped by the dashboard's Repair button: publish the address again now
}

func findCloudflared(configured string, dirs []string) string {
	if configured != "" {
		return configured
	}
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	for _, d := range dirs {
		for _, p := range []string{filepath.Join(d, name), filepath.Join(d, "bin", name)} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

// probePublic asks Mirror's own public address whether it answers, the same way an AI app would reach it.
func probePublic(base string) bool {
	if base == "" {
		return true
	}
	cl := &http.Client{Timeout: 8 * time.Second}
	r, err := cl.Get(strings.TrimRight(base, "/") + "/healthz")
	if err != nil {
		return false
	}
	defer r.Body.Close()
	return r.StatusCode == 200
}

// watchTunnel keeps checking an address that was just published, and returns why it stopped:
//
//	"changed" the tunnel settings changed
//	"resume"  the clock jumped (the PC slept or hibernated), so the address must be published again
//	"probe"   the address no longer answers from outside (two checks in a row)
//	"timer"   periodic refresh (long), so a Tailscale restart is also repaired
//	"stop"    Mirror is shutting down
//
// Without this the address was only rechecked every five minutes and Claude/ChatGPT saw errors after sleep.
func watchTunnel(ctx context.Context, get func() tunnelCfg, c tunnelCfg, pub string, probe func(string) bool, every, refresh time.Duration, now func() time.Time) string {
	last := now().Round(0) // Round(0) drops the monotonic reading, which can stand still while the PC sleeps
	start := last
	fails := 0
	for {
		if ctx.Err() != nil {
			return "stop"
		}
		sleepCtx(ctx, every)
		if ctx.Err() != nil {
			return "stop"
		}
		if n := get(); n.Mode != c.Mode || n.Token != c.Token || n.PublicURL != c.PublicURL || n.APIAddr != c.APIAddr || n.Kick != c.Kick {
			return "changed"
		}
		t := now().Round(0)
		if t.Sub(last) > 3*every {
			return "resume"
		}
		last = t
		if t.Sub(start) >= refresh {
			return "timer"
		}
		if probe(pub) {
			fails = 0
		} else if fails++; fails >= 2 {
			return "probe"
		}
	}
}

// runTunnelLoop keeps an outbound-only tunnel alive and reports the public URL through report().
// sleepOrChange sleeps up to d but returns early when the chosen tunnel settings change,
// so a change in the dashboard takes effect within seconds instead of at the next restart.
func sleepOrChange(ctx context.Context, d time.Duration, get func() tunnelCfg, c tunnelCfg) {
	end := time.Now().Add(d)
	for ctx.Err() == nil && time.Now().Before(end) {
		sleepCtx(ctx, 3*time.Second)
		if n := get(); n.Mode != c.Mode || n.Token != c.Token || n.PublicURL != c.PublicURL || n.APIAddr != c.APIAddr || n.Kick != c.Kick {
			return
		}
	}
}

func runTunnelLoop(ctx context.Context, get func() tunnelCfg, report func(url, status string), dirs []string) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		c := get()
		switch c.Mode {
		case "none":
			report("", "Local only")
			sleepOrChange(ctx, 30*time.Second, get, c)
			continue
		case "external":
			report(c.PublicURL, "External tunnel")
			sleepOrChange(ctx, 30*time.Second, get, c)
			continue
		case "tailscale":
			pub := ""
			rep := func(u, st string) {
				if u != "" {
					pub = u
				}
				report(u, st)
			}
			if runTailscaleOnce(c, rep) {
				why := watchTunnel(ctx, get, c, pub, probePublic, 30*time.Second, 10*time.Minute, time.Now)
				if why == "probe" || why == "resume" {
					report(pub, "Reconnecting")
				}
			} else {
				sleepOrChange(ctx, 20*time.Second, get, c)
			}
			continue
		case "":
			sleepCtx(ctx, 3*time.Second) // config not received yet
			continue
		}
		bin := findCloudflared(c.Cloudflared, dirs)
		if bin == "" {
			report("", "Tunnel program missing. Run the installer again.")
			sleepOrChange(ctx, 30*time.Second, get, c)
			continue
		}
		args := []string{"tunnel", "--no-autoupdate", "--url", "http://" + c.APIAddr}
		if c.Mode == "token" {
			args = []string{"tunnel", "--no-autoupdate", "run", "--token", c.Token}
		}
		cctx, ccancel := context.WithCancel(ctx)
		go func(c tunnelCfg) { // stop this tunnel as soon as the settings change
			t := time.NewTicker(4 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-cctx.Done():
					return
				case <-t.C:
					if n := get(); n.Mode != c.Mode || n.Token != c.Token || n.APIAddr != c.APIAddr || n.Kick != c.Kick {
						ccancel()
						return
					}
				}
			}
		}(c)
		cmd := quietCommandContext(cctx, bin, args...)
		cmd.Cancel = func() error { killTree(cmd); return nil }
		stderr, err := cmd.StderrPipe()
		started := time.Now()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			report("", "Tunnel could not start: "+err.Error())
		} else {
			report("", "Starting")
			sc := bufio.NewScanner(stderr)
			for sc.Scan() {
				line := sc.Text()
				if c.Mode == "quick" {
					if u := reQuickURL.FindString(line); u != "" {
						report(u, "Online (temporary address)")
					}
				} else if strings.Contains(line, "Registered tunnel connection") {
					st := "Online"
					if c.PublicURL == "" {
						st = "Set your public address in Settings"
					}
					report(c.PublicURL, st)
				}
			}
			_ = cmd.Wait()
			report("", "Reconnecting")
		}
		ccancel()
		if time.Since(started) > 2*time.Minute {
			backoff = 2 * time.Second
		}
		sleepCtx(ctx, backoff)
		if backoff < time.Minute {
			backoff *= 2
		}
	}
}

func findTailscale() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, p := range []string{`C:\Program Files\Tailscale\tailscale.exe`, `C:\Program Files (x86)\Tailscale\tailscale.exe`} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

// tailnetSelfURL returns this PC's own https://<name>.ts.net address as the local Tailscale reports it, or "".
func tailnetSelfURL() string {
	bin := findTailscale()
	if bin == "" {
		return ""
	}
	var st struct {
		BackendState string
		Self         struct{ DNSName string }
	}
	out, err := quietCommand(bin, "status", "--json").Output()
	if err != nil || json.Unmarshal(out, &st) != nil || st.Self.DNSName == "" {
		return ""
	}
	return "https://" + strings.ToLower(strings.TrimSuffix(st.Self.DNSName, "."))
}

// tailnetURLOK decides whether the protected service accepts a *.ts.net address from the user-level helper.
// The address must look like one of ours; when the local Tailscale can say what this PC's name is, it must match exactly.
func tailnetURLOK(u string) bool {
	if !reTailnetHost.MatchString(u) {
		return false
	}
	if self := tailnetSelfURL(); self != "" {
		return u == self
	}
	return true
}

// runTailscaleOnce publishes the API through Tailscale Funnel (permanent *.ts.net address)
// and the dashboard privately inside your own tailnet (phone/laptop with Tailscale only).
func runTailscaleOnce(c tunnelCfg, report func(url, status string)) bool {
	bin := findTailscale()
	if bin == "" {
		report("", "Install Tailscale for a permanent address")
		return false
	}
	var st struct {
		BackendState string
		Self         struct{ DNSName string }
	}
	out, err := quietCommand(bin, "status", "--json").Output()
	if err != nil || json.Unmarshal(out, &st) != nil {
		report("", "Open Tailscale from the Start menu")
		return false
	}
	if st.BackendState != "Running" {
		report("", "Sign in to Tailscale from the system tray")
		return false
	}
	_, port, _ := net.SplitHostPort(c.APIAddr)
	if o, err := quietCommand(bin, "funnel", "--bg", port).CombinedOutput(); err != nil {
		report("", "Turn on Funnel for this PC in Tailscale. "+truncate(strings.TrimSpace(string(o)), 300))
		return false
	}
	if c.AdminAddr != "" {
		_ = quietCommand(bin, "serve", "--bg", "--https=8443", "http://"+c.AdminAddr).Run()
	}
	if st.Self.DNSName != "" {
		report("https://"+strings.TrimSuffix(st.Self.DNSName, "."), "Online (permanent address)")
		return true
	}
	return false
}

// runTunnel is the standard-mode (single process) entry point.
func (a *App) runTunnel(ctx context.Context) {
	get := func() tunnelCfg {
		c := a.cfg()
		return tunnelCfg{Mode: c.Tunnel, Token: c.TunnelToken, APIAddr: c.APIAddr, AdminAddr: c.AdminAddr, PublicURL: c.PublicURL, Cloudflared: c.Cloudflared}
	}
	exe, _ := os.Executable()
	runTunnelLoop(ctx, get, a.setPublicURL, []string{a.dir, filepath.Dir(exe)})
}
