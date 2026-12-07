package main

import (
	"context"
	"testing"
	"time"
)

func watchCfg() func() tunnelCfg {
	return func() tunnelCfg { return tunnelCfg{Mode: "tailscale", APIAddr: "127.0.0.1:7777"} }
}

func TestWatchTunnelReasons(t *testing.T) {
	c := tunnelCfg{Mode: "tailscale", APIAddr: "127.0.0.1:7777"}
	base := time.Unix(1_800_000_000, 0)
	tick := func(step time.Duration) func() time.Time {
		cur := base
		return func() time.Time { cur = cur.Add(step); return cur }
	}
	ok := func(string) bool { return true }
	bad := func(string) bool { return false }
	ctx := context.Background()

	// address stops answering: noticed after two failed checks, not one
	n := 0
	probe := func(string) bool { n++; return false }
	if w := watchTunnel(ctx, watchCfg(), c, "https://x", probe, time.Millisecond, time.Hour, tick(time.Millisecond)); w != "probe" || n != 2 {
		t.Fatalf("want probe after 2 fails, got %q n=%d", w, n)
	}
	// one failure then recovery does not trigger anything; ends by the refresh timer
	calls := 0
	flaky := func(string) bool { calls++; return calls != 2 }
	if w := watchTunnel(ctx, watchCfg(), c, "https://x", flaky, time.Millisecond, 50*time.Millisecond, tick(time.Millisecond)); w != "timer" {
		t.Fatalf("flaky single failure: %q", w)
	}
	// clock jump (sleep/hibernate) is noticed at once, before any probe
	jumped := false
	clock := func() time.Time {
		if !jumped {
			jumped = true
			return base
		}
		return base.Add(8 * time.Hour)
	}
	if w := watchTunnel(ctx, watchCfg(), c, "https://x", bad, time.Millisecond, time.Hour, clock); w != "resume" {
		t.Fatalf("want resume, got %q", w)
	}
	// settings change
	changed := func() tunnelCfg { return tunnelCfg{Mode: "none"} }
	if w := watchTunnel(ctx, changed, c, "https://x", ok, time.Millisecond, time.Hour, tick(time.Millisecond)); w != "changed" {
		t.Fatalf("want changed, got %q", w)
	}
	// shutdown
	cc, cancel := context.WithCancel(ctx)
	cancel()
	if w := watchTunnel(cc, watchCfg(), c, "https://x", ok, time.Millisecond, time.Hour, tick(time.Millisecond)); w != "stop" {
		t.Fatalf("want stop, got %q", w)
	}
}

func TestProbePublic(t *testing.T) {
	if !probePublic("") {
		t.Fatal("empty address must not count as a failure")
	}
	if probePublic("http://127.0.0.1:1") {
		t.Fatal("closed port must fail")
	}
}
