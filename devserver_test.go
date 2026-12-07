package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"
)

// TestDevServer runs the real dashboard against the real Guardian/Worker setup, for hand and browser testing.
// It only runs when MIRROR_DEVSERVER is set: MIRROR_DEVSERVER=60 go test -run TestDevServer -timeout 0
func TestDevServer(t *testing.T) {
	secs, _ := strconv.Atoi(os.Getenv("MIRROR_DEVSERVER"))
	if secs <= 0 {
		t.Skip("set MIRROR_DEVSERVER=<seconds> to run")
	}
	a, work, stop := newHardened(t)
	defer stop()
	a.c.AdminAddr = "127.0.0.1:17778"
	a.c.Tunnel = "tailscale"
	a.setPublicURL("https://example-pc.tail0000.ts.net", "Online (permanent address)")
	a.c.PublicURL = "https://example-pc.tail0000.ts.net"
	a.updateConfig(func(c *Config) { c.DefaultLevel = LvlGate })
	tok := adminTokenForTest(t, a)
	// the box on the PC: answers Yes after a moment, and records what it said
	var asked []string
	a.confirmFn = func(title, text string, d time.Duration) int {
		asked = append(asked, title)
		time.Sleep(1500 * time.Millisecond)
		return 6
	}
	a.noti.hook = func(ap *Approval, reminder bool) {
		if !reminder {
			go a.askOnPC(ap)
		}
	}
	go http.ListenAndServe("127.0.0.1:17778", a.adminMux())
	dev := http.NewServeMux()
	dev.HandleFunc("/dev/info", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"token": tok, "work": work, "asked": asked})
	})
	dev.HandleFunc("/dev/call", func(w http.ResponseWriter, r *http.Request) {
		var args map[string]any
		_ = json.Unmarshal([]byte(r.URL.Query().Get("args")), &args)
		res, err := a.CallTool(r.URL.Query().Get("tool"), args, "dev")
		out := map[string]any{"result": res}
		if err != nil {
			out["error"] = err.Error()
		}
		json.NewEncoder(w).Encode(out)
	})
	go http.ListenAndServe("127.0.0.1:17779", dev)
	time.Sleep(time.Duration(secs) * time.Second)
}
