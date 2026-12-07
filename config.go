package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
)

// Zone levels, most to least restricted.
const (
	LvlSecret = "secret" // no read, no write
	LvlLocked = "locked" // read only, never writable
	LvlGate   = "gate"   // every task (even reading) needs approval; the default for unlisted paths
	LvlAsk    = "ask"    // reading is free, writing needs approval
	LvlWork   = "work"   // write allowed automatically inside an approved task
	LvlProd   = "prod"   // write needs approval for every task
)

type ZoneCfg struct {
	Path  string `json:"path"`
	Level string `json:"level"`
}

type Config struct {
	APIAddr        string     `json:"api_addr"`
	AdminAddr      string     `json:"admin_addr"`
	WorkerAddr     string     `json:"worker_addr"`
	Hardened       bool       `json:"hardened"`        // approvals and secrets live in an elevated Guardian
	Token          string     `json:"token"`           // secret in the public connector URL (the "Main link")
	Links          []Link     `json:"links,omitempty"` // extra named links, one per AI app, each revocable and optionally expiring
	AdminHash      string     `json:"admin_hash"`      // sha256 of the dashboard token (plaintext never stored)
	Mode           string     `json:"mode"`            // cautious | balanced | handsoff
	Zones          []ZoneCfg  `json:"zones"`
	PassSalt       string     `json:"pass_salt"`
	PassHash       string     `json:"pass_hash"`                  // PBKDF2 of the dashboard passcode (optional)
	AdminHost      string     `json:"admin_host"`                 // extra private host name (Tailscale) allowed to reach the dashboard
	DefaultLevel   string     `json:"default_level"`              // for paths in no zone: ask (default) | locked (look only) | secret (hidden)
	SecretNames    []string   `json:"secret_names"`               // file-name globs never readable/writable
	Update         *UpdateCfg `json:"update,omitempty"`           // daily signed self-update (repo, public key, time)
	RememberMin    *int       `json:"remember_minutes,omitempty"` // how long a Yes also covers the same folders for the same AI (nil = 60, 0 = off)
	DefaultMinutes int        `json:"default_minutes"`
	MaxMinutes     int        `json:"max_minutes"`
	ApprovalTTLMin int        `json:"approval_ttl_minutes"`
	RemindMin      int        `json:"remind_minutes"`
	MaxOps         int        `json:"max_ops_per_task"`
	BackupDays     int        `json:"backup_days"`
	Sound          bool       `json:"sound"`
	SoundFile      string     `json:"sound_file"`
	NtfyServer     string     `json:"ntfy_server"`
	NtfyTopic      string     `json:"ntfy_topic"`
	Tunnel         string     `json:"tunnel"` // quick | token | tailscale | external | none
	TunnelToken    string     `json:"tunnel_token"`
	PublicURL      string     `json:"public_url"`
	Cloudflared    string     `json:"cloudflared"`
}

var homeOverride string

func dataDir() string {
	if homeOverride != "" {
		return homeOverride
	}
	if d := os.Getenv("MIRROR_HOME"); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "Mirror")
		}
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "share", "mirror")
}

func newToken(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func defaultSecretNames() []string {
	return []string{".env", ".env.*", "*.pem", "*.key", "*.pfx", "*.p12", "*.kdbx", "*.ppk",
		"id_rsa*", "id_ed25519*", "id_ecdsa*", ".npmrc", ".pypirc", ".netrc", "credentials", "*.keystore"}
}

func defaultZones(home, data string) []ZoneCfg {
	j := filepath.Join
	z := []ZoneCfg{
		{data, LvlSecret},
		{workerDataDir(), LvlSecret},
		{j(home, ".ssh"), LvlSecret},
		{j(home, ".aws"), LvlSecret},
		{j(home, ".gnupg"), LvlSecret},
		{j(home, ".azure"), LvlSecret},
		{j(home, ".kube"), LvlSecret},
		{j(home, "MirrorWork"), LvlWork},
	}
	if runtime.GOOS == "windows" {
		sysroot := envOr("SystemRoot", `C:\Windows`)
		z = append(z,
			ZoneCfg{j(home, `AppData\Roaming\Mozilla`), LvlSecret},
			ZoneCfg{j(home, `AppData\Local\Google\Chrome\User Data`), LvlSecret},
			ZoneCfg{j(home, `AppData\Local\Microsoft\Edge\User Data`), LvlSecret},
			ZoneCfg{j(home, `AppData\Roaming\Microsoft\Credentials`), LvlSecret},
			ZoneCfg{j(home, `AppData\Local\Microsoft\Credentials`), LvlSecret},
			ZoneCfg{j(home, `AppData\Roaming\Microsoft\Protect`), LvlSecret},
			ZoneCfg{j(sysroot, `System32\config`), LvlSecret},
			ZoneCfg{sysroot, LvlLocked},
			ZoneCfg{envOr("ProgramFiles", `C:\Program Files`), LvlLocked},
			ZoneCfg{envOr("ProgramFiles(x86)", `C:\Program Files (x86)`), LvlLocked},
			ZoneCfg{envOr("ProgramData", `C:\ProgramData`), LvlLocked},
		)
	} else {
		z = append(z,
			ZoneCfg{j(home, ".config/google-chrome"), LvlSecret},
			ZoneCfg{"/etc/shadow", LvlSecret},
			ZoneCfg{"/etc", LvlLocked},
			ZoneCfg{"/usr", LvlLocked},
			ZoneCfg{"/bin", LvlLocked},
			ZoneCfg{"/sbin", LvlLocked},
			ZoneCfg{"/lib", LvlLocked},
			ZoneCfg{"/boot", LvlLocked},
		)
	}
	return z
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func newConfig() (*Config, string) {
	home, _ := os.UserHomeDir()
	if h := os.Getenv("MIRROR_USER_HOME"); h != "" {
		home = h
	}
	admin := newToken(16)
	c := &Config{
		APIAddr: "127.0.0.1:7777", AdminAddr: "127.0.0.1:7778", WorkerAddr: "127.0.0.1:7779",
		Token: newToken(32), AdminHash: hashToken(admin),
		Mode: "balanced", DefaultMinutes: 60, MaxMinutes: 240,
		ApprovalTTLMin: 30, RemindMin: 5, MaxOps: 1000, BackupDays: 14,
		Sound: true, NtfyServer: "https://ntfy.sh", Tunnel: "quick",
		SecretNames: defaultSecretNames(),
	}
	c.Zones = defaultZones(home, dataDir())
	return c, admin
}

func configPath() string { return filepath.Join(dataDir(), "config.json") }

func loadConfig() (*Config, error) {
	b, err := os.ReadFile(configPath())
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, err
	}
	// fill defaults for fields added in later versions
	d, _ := newConfig()
	if c.APIAddr == "" {
		c.APIAddr = d.APIAddr
	}
	if c.AdminAddr == "" {
		c.AdminAddr = d.AdminAddr
	}
	if c.WorkerAddr == "" {
		c.WorkerAddr = d.WorkerAddr
	}
	if c.Mode == "" {
		c.Mode = "balanced"
	}
	if c.DefaultMinutes == 0 {
		c.DefaultMinutes = d.DefaultMinutes
	}
	if c.MaxMinutes == 0 {
		c.MaxMinutes = d.MaxMinutes
	}
	if c.ApprovalTTLMin == 0 {
		c.ApprovalTTLMin = d.ApprovalTTLMin
	}
	if c.RemindMin == 0 {
		c.RemindMin = d.RemindMin
	}
	if c.MaxOps == 0 {
		c.MaxOps = d.MaxOps
	}
	if c.BackupDays == 0 {
		c.BackupDays = d.BackupDays
	}
	if c.NtfyServer == "" {
		c.NtfyServer = d.NtfyServer
	}
	if c.Tunnel == "" {
		c.Tunnel = "quick"
	}
	if len(c.SecretNames) == 0 {
		c.SecretNames = defaultSecretNames()
	}
	return c, nil
}

// saveConfig writes atomically and keeps 3 rolling backups.
func saveConfig(c *Config) error {
	p := configPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if old, err := os.ReadFile(p); err == nil {
		for i := 3; i > 1; i-- {
			if b, err := os.ReadFile(p + ".bak" + string(rune('0'+i-1))); err == nil {
				_ = os.WriteFile(p+".bak"+string(rune('0'+i)), b, 0o600)
			}
		}
		_ = os.WriteFile(p+".bak1", old, 0o600)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(p, b)
}

func atomicWrite(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// rememberMinutes is how long a Yes also covers the same folders for the same AI link. Unset means 60; 0 turns it off.
func (c *Config) rememberMinutes() int {
	if c.RememberMin == nil {
		return 60
	}
	return *c.RememberMin
}
