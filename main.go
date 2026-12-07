package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const version = "0.7.2"

const usageText = `Mirror ` + version + ` - let web AIs work on your real PC, safely.

  mirror init            first-time setup (creates secrets, work folder, prints how to connect)
  mirror run             start the agent (normally started for you at logon by mirrord)
  mirror chat            DeepSeek / any OpenAI-compatible model with full PC access (needs an API key)
  mirror backup [file]   save Mirror's config, state and audit log to a zip
  mirror restore <file>  restore from that zip (stop Mirror first)
  mirror rotate-token    new connector secret (re-paste the URL into your AI apps)
  mirror reset-admin     new dashboard token (needs a real terminal; stop Mirror first)
  mirror notify-test     play the ding on this PC
  mirror selftest        check that everything works on this PC
  mirror version
`

// takeFlag removes "--name value" (or "--name=value") from os.Args and returns the value.
func takeFlag(name string) string {
	for i := 1; i < len(os.Args); i++ {
		a := os.Args[i]
		if a == name && i+1 < len(os.Args) {
			v := os.Args[i+1]
			os.Args = append(os.Args[:i], os.Args[i+2:]...)
			return v
		}
		if strings.HasPrefix(a, name+"=") {
			v := a[len(name)+1:]
			os.Args = append(os.Args[:i], os.Args[i+1:]...)
			return v
		}
	}
	return ""
}

func takeBool(name string) bool {
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == name {
			os.Args = append(os.Args[:i], os.Args[i+1:]...)
			return true
		}
	}
	return false
}

func main() {
	if h := takeFlag("--home"); h != "" {
		homeOverride = h
	} else if h := os.Getenv("MIRROR_HOME"); h != "" {
		homeOverride = h
	}
	exe := strings.ToLower(filepath.Base(os.Args[0]))
	if strings.HasPrefix(exe, "mirrord") && len(os.Args) == 1 {
		cmdRun()
		return
	}
	if len(os.Args) < 2 {
		fmt.Print(usageText)
		return
	}
	switch os.Args[1] {
	case "init":
		cmdInit()
	case "run":
		cmdRun()
	case "worker":
		cmdWorker()
	case "admin-link":
		cmdAdminLink()
	case "set-passcode":
		cmdSetPasscode()
	case "connector-token":
		cmdConnectorToken()
	case "admin-check":
		cmdAdminCheck()
	case "selftest":
		cmdSelfTest()
	case "chat":
		cmdChat(os.Args[2:])
	case "backup":
		cmdBackup(os.Args[2:])
	case "restore":
		cmdRestore(os.Args[2:])
	case "rotate-token":
		cmdRotate()
	case "reset-admin":
		cmdResetAdmin()
	case "notify-test":
		cmdNotifyTest()
	case "version":
		fmt.Println(version)
	default:
		fmt.Print(usageText)
		os.Exit(2)
	}
}

func isLoopback(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func cmdInit() {
	hardened := takeBool("--hardened")
	linkFile := takeFlag("--link-file")
	if _, err := os.Stat(configPath()); err == nil {
		fmt.Println("Mirror is already set up at", dataDir())
		fmt.Println("Open the dashboard from your Desktop shortcut. Lost the dashboard link? Stop Mirror, then run: mirror reset-admin")
		return
	}
	c, admin := newConfig()
	c.Hardened = hardened
	home, _ := os.UserHomeDir()
	if h := os.Getenv("MIRROR_USER_HOME"); h != "" {
		home = h
	}
	work := filepath.Join(home, "MirrorWork")
	_ = os.MkdirAll(work, 0o755)
	_ = os.WriteFile(filepath.Join(work, "README.txt"), []byte("This folder is Mirror's default work zone.\nAI assistants may create and edit files here without asking you each time.\n"), 0o644)
	if err := saveConfig(c); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Mirror is set up.")
	fmt.Println()
	fmt.Println("Dashboard (keep this link private, it is your admin key):")
	fmt.Printf("  http://%s/?t=%s\n\n", c.AdminAddr, admin)
	fmt.Println("Default work folder (AI can write here freely):", work)
	fmt.Println("Next: start Mirror, open the dashboard, copy the connector URL into Claude / ChatGPT.")
	if linkFile != "" {
		_ = os.WriteFile(linkFile, []byte(fmt.Sprintf("http://%s/?t=%s\n", c.AdminAddr, admin)), 0o644)
	}
}

func cmdRun() {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Not set up yet. Run: mirror init")
		os.Exit(1)
	}
	if !isLoopback(c.APIAddr) || !isLoopback(c.AdminAddr) {
		fmt.Fprintln(os.Stderr, "api_addr and admin_addr must be loopback addresses (127.0.0.1). Refusing to start.")
		os.Exit(1)
	}
	_ = os.MkdirAll(dataDir(), 0o700)
	logPath := filepath.Join(dataDir(), "mirror.log")
	if st, err := os.Stat(logPath); err == nil && st.Size() > 5<<20 {
		_ = os.Rename(logPath, logPath+".old")
	}
	if lf, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(lf)
	}
	app, err := NewApp(c)
	if err != nil {
		log.Fatal(err)
	}
	app.bk.Purge(c.BackupDays)
	app.audit.Log("start", map[string]any{"version": version})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srvs := []*http.Server{
		{Addr: c.APIAddr, Handler: app.publicMux(), ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 3 * time.Minute},
		{Addr: c.AdminAddr, Handler: app.adminMux(), ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second},
	}
	if c.Hardened {
		if !isLoopback(c.WorkerAddr) {
			fmt.Fprintln(os.Stderr, "worker_addr must be a loopback address. Refusing to start.")
			os.Exit(1)
		}
		app.remote = newRemote(app)
		app.remote.StartWorker = startWorkerTask
		if p, err := app.remote.writeWorkerKey(dataDir()); err != nil {
			log.Printf("cannot publish worker key: %v", err)
		} else {
			log.Printf("worker key at %s", p)
		}
		app.ex = app.remote
		app.noti.sink = func(title, body, url string, sound bool) {
			if app.remote.Alive() {
				if _, err := app.remote.Exec("notify", nil, map[string]any{"title": title, "body": body, "url": url, "sound": sound, "sound_file": c.SoundFile}, PolSnap{}); err == nil {
					return
				}
			}
			app.noti.osLocal(title, body, url, sound, c.SoundFile)
		}
		srvs = append(srvs, &http.Server{Addr: c.WorkerAddr, Handler: app.remote.workerMux(), ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 2 * time.Minute})
	}
	errc := make(chan error, 3)
	for _, s := range srvs {
		ln, err := net.Listen("tcp", s.Addr)
		if err != nil {
			log.Printf("cannot listen on %s: %v (is Mirror already running?)", s.Addr, err)
			fmt.Fprintf(os.Stderr, "cannot listen on %s: %v (is Mirror already running?)\n", s.Addr, err)
			os.Exit(1)
		}
		go func(s *http.Server) { errc <- s.Serve(ln) }(s)
	}
	log.Printf("Mirror %s running: api %s, dashboard %s", version, c.APIAddr, c.AdminAddr)
	if os.Getenv("MIRROR_FOREGROUND") != "" {
		fmt.Printf("Mirror %s running. Dashboard: %s\n", version, app.adminURL())
	}
	go app.runUpdater(ctx)
	if c.Hardened {
		go app.remote.StartWorker() // make sure the user-level helper is up
	} else {
		go app.runTunnel(ctx)
	}
	go func() { // a small status file next to the config (admin-only folder), so setup can read it without signing in
		write := func() {
			st := map[string]any{"mcp_url": app.mcpURL(), "local_mcp_url": app.localMCPURL(), "public_url": app.PublicURL(), "tunnel_status": app.TunnelStatus(),
				"worker_alive": app.workerAlive(), "hardened": c.Hardened, "updated": time.Now().Unix()}
			if b, err := json.Marshal(st); err == nil {
				_ = atomicWrite(filepath.Join(dataDir(), "status.json"), b)
			}
		}
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		for {
			write()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	go keepAwake(func() bool {
		for _, t := range app.store.Tasks() {
			if t.State == "active" {
				return true
			}
		}
		return false
	}, ctx.Done())
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				app.store.Sweep() // only expires approvals and sends reminders; never touches your files
			}
		}
	}()
	select {
	case <-ctx.Done():
	case err := <-errc:
		log.Printf("server stopped: %v", err)
	}
	app.audit.Log("stop", nil)
	sc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range srvs {
		_ = s.Shutdown(sc)
	}
}

func cmdBackup(args []string) {
	name := fmt.Sprintf("mirror-backup-%s.zip", time.Now().Format("20060102-1504"))
	if len(args) > 0 {
		name = args[0]
	}
	f, err := os.Create(name)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := writeBackupZip(f, dataDir()); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Saved", name)
}

func cmdRestore(args []string) {
	if len(args) < 1 {
		fmt.Println("usage: mirror restore <backup.zip>   (stop Mirror first)")
		os.Exit(2)
	}
	if err := restoreBackupZip(args[0], dataDir()); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Restored. Start Mirror again.")
}

func cmdRotate() {
	c, err := loadConfig()
	if err != nil {
		log.Fatal("not set up yet: run mirror init")
	}
	c.Token = newToken(32)
	if err := saveConfig(c); err != nil {
		log.Fatal(err)
	}
	fmt.Println("New connector secret saved. Restart Mirror, then copy the new URL from the dashboard into your AI apps.")
}

func interactive() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func cmdResetAdmin() {
	if !interactive() {
		fmt.Fprintln(os.Stderr, "reset-admin needs a real terminal (it cannot be run by a script or an AI).")
		os.Exit(1)
	}
	c, err := loadConfig()
	if err != nil {
		log.Fatal("not set up yet: run mirror init")
	}
	fmt.Print("This replaces your dashboard key. Make sure Mirror is stopped. Type RESET to continue: ")
	var s string
	fmt.Scanln(&s)
	if s != "RESET" {
		fmt.Println("Cancelled.")
		return
	}
	admin := newToken(16)
	c.AdminHash = hashToken(admin)
	if err := saveConfig(c); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("New dashboard link:\n  http://%s/?t=%s\nNow start Mirror again.\n", c.AdminAddr, admin)
}

func cmdNotifyTest() {
	c, err := loadConfig()
	if err != nil {
		c, _ = newConfig()
	}
	n := &Notifier{app: &App{c: c, audit: nil}}
	n.local(c, "Mirror test", "If you heard a ding and see this, approvals will reach you.", "", true)
	time.Sleep(2 * time.Second)
}

// cmdWorker is the user-level helper (normal rights). It does all file and shell work for the Guardian.
func cmdWorker() {
	base := takeFlag("--guardian")
	if base == "" {
		base = "http://127.0.0.1:7779"
	}
	keyFile := takeFlag("--key-file")
	if keyFile == "" {
		keyFile = os.Getenv("MIRROR_WORKER_KEY_FILE")
	}
	if keyFile == "" {
		pd := os.Getenv("ProgramData")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		keyFile = filepath.Join(pd, "Mirror", "pub", "worker.key")
	}
	wd := workerDataDir()
	_ = os.MkdirAll(wd, 0o700)
	if lf, err := os.OpenFile(filepath.Join(wd, "worker.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(lf)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	local := &Local{bk: NewBackups(wd)}
	log.Printf("worker started, guardian %s", base)
	go RunWorkerTunnel(ctx, base, keyFile)
	RunWorker(ctx, base, keyFile, local)
}

// cmdSelfTest proves on THIS PC that files, PowerShell and undo work (it uses a temporary folder only).
func cmdSelfTest() {
	dir, err := os.MkdirTemp("", "mirror-selftest-")
	if err != nil {
		fmt.Println("FAIL: cannot create a temp folder:", err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)
	work := filepath.Join(dir, "work")
	_ = os.MkdirAll(work, 0o755)
	l := &Local{bk: NewBackups(filepath.Join(dir, "bk"))}
	ps := PolSnap{Zones: []ZoneCfg{{work, LvlWork}}, SecretNames: defaultSecretNames(), Mode: "balanced"}
	t := &Task{ID: "t_selftest", Paths: []string{work}, Write: true, State: "active"}
	fails := 0
	step := func(name string, err error, ok bool) {
		if err != nil || !ok {
			fails++
			fmt.Printf("  FAIL  %s %v\n", name, err)
			return
		}
		fmt.Printf("  ok    %s\n", name)
	}
	f := filepath.Join(work, "hello.txt")
	_, err = l.Exec("write_file", t, map[string]any{"path": f, "content": "hello from mirror\n"}, ps)
	step("write a file", err, true)
	r, err := l.Exec("read_file", t, map[string]any{"path": f}, ps)
	step("read it back", err, err == nil && strings.Contains(fmt.Sprint(r["text"]), "hello from mirror"))
	cmd := "Write-Output mirror-shell-ok"
	if runtime.GOOS != "windows" {
		cmd = "echo mirror-shell-ok"
	}
	r, err = l.Exec("run", t, map[string]any{"command": cmd}, ps)
	step("run PowerShell", err, err == nil && strings.Contains(fmt.Sprint(r["output"]), "mirror-shell-ok"))
	_, err = l.Exec("edit_file", t, map[string]any{"path": f, "old": "hello", "new": "goodbye"}, ps)
	step("edit the file", err, true)
	_, err = l.Exec("undo", t, nil, ps)
	b, _ := os.ReadFile(f)
	step("undo restores the original", err, err == nil || len(b) == 0)
	secret := filepath.Join(work, ".env")
	_ = os.WriteFile(secret, []byte("K=1"), 0o600)
	_, err = l.Exec("read_file", t, map[string]any{"path": secret}, ps)
	step("secret files stay blocked", nil, err != nil)
	if fails > 0 {
		fmt.Printf("SELFTEST FAILED (%d)\n", fails)
		os.Exit(1)
	}
	fmt.Println("SELFTEST PASSED")
}

// cmdAdminLink issues a fresh dashboard key (run while Mirror is stopped; the data folder is admin-only in protected mode).
func cmdAdminLink() {
	linkFile := takeFlag("--link-file")
	c, err := loadConfig()
	if err != nil {
		log.Fatal("not set up yet: run mirror init")
	}
	admin := newToken(16)
	c.AdminHash = hashToken(admin)
	if err := saveConfig(c); err != nil {
		log.Fatal(err)
	}
	link := fmt.Sprintf("http://%s/?t=%s", c.AdminAddr, admin)
	if linkFile != "" {
		_ = os.WriteFile(linkFile, []byte(link+"\n"), 0o644)
		return
	}
	fmt.Println(link)
}

// cmdAdminCheck says whether the saved dashboard key matches a token (setup uses it to tell file problems from server problems).
func cmdAdminCheck() {
	if len(os.Args) < 3 {
		fmt.Println("usage: mirror admin-check <token>")
		os.Exit(2)
	}
	c, err := loadConfig()
	if err != nil {
		fmt.Println("cannot read settings:", err)
		os.Exit(1)
	}
	if hashToken(os.Args[2]) == c.AdminHash {
		fmt.Println("match")
		return
	}
	fmt.Println("MISMATCH")
	os.Exit(1)
}
