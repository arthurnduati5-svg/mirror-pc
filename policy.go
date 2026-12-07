package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

type zoneN struct {
	path  string // normalized
	raw   string
	level string
}

type Policy struct {
	mu          sync.RWMutex
	zones       []zoneN
	secretNames []string
	mode        string
	def         string
	blockRes    []*regexp.Regexp
	tmp         string
}

func NewPolicy(c *Config) *Policy {
	p := &Policy{}
	p.Reload(c)
	return p
}

func (p *Policy) Reload(c *Config) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.zones = nil
	for _, z := range c.Zones {
		if z.Path == "" {
			continue
		}
		p.zones = append(p.zones, zoneN{normPath(z.Path), z.Path, z.Level})
	}
	// longest path first so the most specific zone wins
	sort.SliceStable(p.zones, func(i, j int) bool { return len(p.zones[i].path) > len(p.zones[j].path) })
	p.secretNames = nil
	for _, n := range c.SecretNames {
		p.secretNames = append(p.secretNames, strings.ToLower(n))
	}
	p.mode = c.Mode
	p.def = LvlGate
	if c.DefaultLevel == LvlLocked || c.DefaultLevel == LvlSecret || c.DefaultLevel == LvlAsk {
		p.def = c.DefaultLevel
	}
	p.tmp = normPath(os.TempDir())
	// patterns that depend on config (Mirror's own ports)
	ports := []string{}
	for _, a := range []string{c.APIAddr, c.AdminAddr} {
		if i := strings.LastIndex(a, ":"); i >= 0 {
			ports = append(ports, regexp.QuoteMeta(a[i+1:]))
		}
	}
	p.blockRes = nil
	if len(ports) > 0 {
		p.blockRes = append(p.blockRes, regexp.MustCompile(`:(`+strings.Join(ports, "|")+`)\b`))
	}
}

func (p *Policy) Mode() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.mode
}

// Level returns the zone level of a path (normalized internally).
func (p *Policy) Level(path string) string {
	n := normPath(path)
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, z := range p.zones {
		if within(n, z.path) {
			return z.level
		}
	}
	return p.def
}

func (p *Policy) isSecretName(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, pat := range p.secretNames {
		if ok, _ := filepath.Match(pat, base); ok {
			return true
		}
	}
	return false
}

// Secret reports whether a path may never be read or written.
func (p *Policy) Secret(path string) bool {
	return p.Level(path) == LvlSecret || p.isSecretName(path)
}

// TaskDecision decides how a new task is handled: "deny", "auto" or "ask".
func (p *Policy) TaskDecision(paths []string, write bool) (string, string) {
	if len(paths) == 0 {
		return "deny", "no folders given: list the folders the task needs"
	}
	decision, reason := "auto", ""
	for _, raw := range paths {
		n := normPath(raw)
		if n == "" {
			return "deny", "empty path"
		}
		lvl := p.Level(n)
		if lvl == LvlSecret {
			return "deny", fmt.Sprintf("%s is in a secret zone and can never be shared with an AI", raw)
		}
		if lvl == LvlGate {
			decision, reason = "ask", fmt.Sprintf("%s is not one of your work folders: reading it needs your OK", raw)
		}
		if !write {
			continue
		}
		switch lvl {
		case LvlLocked:
			return "deny", fmt.Sprintf("%s is a locked system area: it can be read but never changed", raw)
		case LvlProd:
			decision, reason = "ask", fmt.Sprintf("%s is a production folder", raw)
		case LvlGate:
			// already asking
		case LvlAsk:
			if decision == "auto" {
				decision, reason = "ask", fmt.Sprintf("%s is not one of your work folders", raw)
			}
		case LvlWork:
			if p.Mode() == "cautious" && decision == "auto" {
				decision, reason = "ask", "cautious mode asks before every write task"
			}
		}
		if isRoot(n) && decision == "auto" {
			decision, reason = "ask", "whole-drive write access"
		}
	}
	return decision, reason
}

// CheckAccess enforces task scope and zones for the file tools.
func (p *Policy) CheckAccess(t *Task, path string, write bool) (string, error) {
	n := normPath(path)
	if n == "" {
		return "", fmt.Errorf("path is empty")
	}
	if p.Secret(n) {
		return "", fmt.Errorf("%s is protected (secret zone or secret file name) and cannot be accessed. Instead: %s The owner cannot approve this one.", path, blockAdvice[len(blockAdvice)-1].advice)
	}
	inScope := false
	for _, root := range t.Paths {
		if within(n, normPath(root)) {
			inScope = true
			break
		}
	}
	if !inScope {
		return "", fmt.Errorf("%s is outside this task's folders (%s). Start a new task that includes it", path, strings.Join(t.Paths, ", "))
	}
	if write {
		if !t.Write {
			return "", fmt.Errorf("this task is read-only. Start a task with write=true (work-zone folders start instantly)")
		}
		if p.Level(n) == LvlLocked {
			return "", fmt.Errorf("%s is a locked system area and can never be changed", path)
		}
	}
	return n, nil
}

// ---- command classification ----

type rule struct {
	re  *regexp.Regexp
	why string
}

func rules(list ...[2]string) []rule {
	var out []rule
	for _, l := range list {
		out = append(out, rule{regexp.MustCompile(l[0]), l[1]})
	}
	return out
}

var blockRules = rules(
	[2]string{`(?i)\s-e(nc|ncodedcommand)?\s+[A-Za-z0-9+/=]{12,}`, "encoded commands are not allowed (they hide what runs)"},
	[2]string{`(?i)frombase64string`, "base64-decoded execution is not allowed"},
	[2]string{`(?i)downloadstring|downloadfile\s*\(`, "download-and-run is not allowed"},
	[2]string{`(?i)(iex|invoke-expression)\b.*(iwr|irm|invoke-webrequest|invoke-restmethod|curl|wget)`, "download-and-run is not allowed"},
	[2]string{`(?i)(iwr|irm|invoke-webrequest|invoke-restmethod|curl|wget)\b.*\|\s*(iex|invoke-expression|sh|bash|powershell|pwsh)\b`, "download-and-run is not allowed"},
	[2]string{`(?i)(set|add)-mppreference|disable-?(windowsdefender|realtimemonitoring)|(stop|set|disable)-service.*(windefend|mpssvc|wscsvc)`, "changing antivirus settings is not allowed"},
	[2]string{`(?i)netsh\s+advfirewall.*\boff\b|set-netfirewallprofile.*(enabled\s+false|-enabled\s+0)`, "turning the firewall off is not allowed"},
	[2]string{`(?i)format-volume|clear-disk|\bdiskpart\b|\bbcdedit\b|vssadmin\s+delete|wmic\s+shadowcopy|wevtutil\s+cl\b|clear-eventlog|cipher\s+/w|\bformat\s+[a-z]:`, "disk-level and log-wiping commands are not allowed"},
	[2]string{`(?i)mimikatz|lsass|procdump|ntds\.dit|sekurlsa|reg\s+(save|export)\s+hk(lm)\\(sam|security|system)`, "credential access is not allowed"},
	// Only running or stopping Mirror itself is refused. A folder or file that merely has "Mirror" in its name is fine.
	[2]string{`(?i)\bmirrord?\.exe\b`, "Mirror cannot be controlled from inside a task"},
	[2]string{`(?i)(^|[;&|({\n]\s*)["']?[^\s"';&|]*?[\\/]?mirrord?["']?(\s|$)`, "Mirror cannot be controlled from inside a task"},
	[2]string{`(?i)\b(stop-process|taskkill|pkill|kill)\b[^;|&\n]*\bmirror(d|guardian|worker)?\b`, "Mirror cannot be stopped from inside a task"},
	[2]string{`(?i)\b(schtasks|unregister-scheduledtask|disable-scheduledtask|stop-scheduledtask|stop-service|restart-service|set-service|sc(\.exe)?\s+(stop|delete|config))\b[^;|&\n]*\bmirror(d|guardian|worker)?\b`, "Mirror cannot be stopped from inside a task"},
	[2]string{`(?i)win32_process|wmic\s+process|get-ciminstance.*process|\bcommandline\b|/proc/[0-9a-z]+/(cmdline|environ)`, "reading other processes' command lines is not allowed"},
)

var dangerRules = rules(
	[2]string{`(?i)\bsc(\.exe)?\s+(create|config|delete|stop|start)\b|(new|set|remove|stop|restart)-service`, "changes Windows services"},
	[2]string{`(?i)schtasks.*/create|register-scheduledtask|new-scheduledtask`, "creates scheduled tasks"},
	[2]string{`(?i)\breg(\.exe)?\s+(add|delete|import)\s+"?hklm|hklm:?\\.*(set|new|remove)-itemproperty|(set|new|remove)-itemproperty.*hklm`, "changes machine-wide registry"},
	[2]string{`(?i)net\s+user|net\s+localgroup|new-localuser|add-localgroupmember|set-localuser`, "changes user accounts"},
	[2]string{`(?i)shutdown(\.exe)?\s|restart-computer|stop-computer`, "shuts down or restarts the PC"},
	[2]string{`(?i)-verb\s+runas|\brunas\b`, "requests administrator rights"},
	[2]string{`(?i)winget\s+(install|upgrade|uninstall)|choco(latey)?\s+(install|upgrade|uninstall)|msiexec|scoop\s+install|add-appxpackage|remove-appxpackage`, "installs or removes software"},
	[2]string{`(?i)set-executionpolicy`, "changes the PowerShell security policy"},
	[2]string{`(?i)invoke-expression|\biex\b`, "runs dynamically built code"},
	[2]string{`(?i)(invoke-(webrequest|restmethod)|iwr|irm)\b.*-method\s+(post|put|patch)|curl\b.*\s(-d|--data\S*|-F|--form|-T|--upload-file)\s|send-mailmessage|\b(scp|sftp|rclone)\b`, "sends data off this PC"},
	[2]string{`(?i)enable-psremoting|enter-pssession|invoke-command\s+.*-computername`, "remote execution"},
)

var riskyRules = rules(
	[2]string{`(?i)(remove-item|\bri\b|\bdel\b|\berase\b|\brd\b|\brmdir\b).*(-recurse|\s/s\b)|\brm\s+-[a-z]*[rf]`, "recursive delete"},
	[2]string{`(?i)(invoke-webrequest|iwr|invoke-restmethod|irm|start-bitstransfer)\b.*(-outfile|-destination)|certutil.*-urlcache|bitsadmin|curl\b.*(\s-o\s|\s-O\b|--output)|\bwget\b`, "downloads a file"},
	[2]string{`(?i)stop-process.*-force|taskkill.*/f`, "force-kills a process"},
	[2]string{`(?i)\breg(\.exe)?\s+(add|delete)\b|(set|new|remove)-itemproperty`, "changes the registry"},
	[2]string{`(?i)git\s+(push|reset\s+--hard|clean\s+-[a-z]*f|branch\s+-D|checkout\s+--\s)`, "rewrites or publishes git history"},
	[2]string{`(?i)\btakeown\b|\bicacls\b`, "changes file permissions"},
)

var (
	reWriteVerb = regexp.MustCompile(`(?i)\b(remove-item|ri|del|erase|rd|rmdir|rm|move-item|mi|mv|move|copy-item|cp|copy|xcopy|robocopy|set-content|add-content|out-file|new-item|ni|rename-item|ren|rni|mkdir|md|clear-content|tee|tee-object|attrib|icacls|takeown|expand-archive|compress-archive|set-itemproperty|touch|sed\s+-i|truncate|dd)\b|>|\[[\w.]+\]::\w*(Write|Delete|Copy|Move|Create|Append|Set|Replace)`)
	rePathTok   = regexp.MustCompile(`(?i)(?:\b[a-z]:[\\/][^\s"'|;<>,)]*)|(?:\\\\[^\s"'|;<>,)]+)|(?:%[A-Za-z0-9_()]+%[\\/][^\s"'|;<>,)]*)|(?:\$env:[A-Za-z_]+[\\/][^\s"'|;<>,)]*)|(?:~[\\/][^\s"'|;<>,)]*)`)
	reUnixTok   = regexp.MustCompile(`(?:^|[\s"'=(])(/[A-Za-z0-9_.\-/]+)`)
	reSegSplit  = regexp.MustCompile(`[|;&\n]+`)
	reAssign    = regexp.MustCompile(`^\s*\$[\w:]+\s*=\s*`)
	roWords     = map[string]bool{
		"where-object": true, "where": true, "?": true, "%": true, "foreach-object": true, "foreach": true,
		"sort-object": true, "sort": true, "measure-object": true, "measure": true, "group-object": true,
		"ft": true, "fl": true, "fw": true, "out-string": true, "out-host": true, "write-output": true,
		"write-host": true, "echo": true, "test-path": true, "resolve-path": true, "split-path": true,
		"join-path": true, "convertto-json": true, "convertfrom-json": true, "convertto-csv": true,
		"import-csv": true, "sls": true, "dir": true, "ls": true, "gci": true, "gc": true, "cat": true,
		"type": true, "pwd": true, "cd": true, "set-location": true, "whoami": true, "hostname": true,
		"ipconfig": true, "systeminfo": true, "tasklist": true, "ver": true, "findstr": true, "find": true,
		"head": true, "tail": true, "grep": true, "wc": true, "uname": true, "df": true, "du": true,
		"stat": true, "which": true, "date": true, "env": true, "printenv": true, "uniq": true, "tree": true,
		"nvidia-smi": true, "node": false, "ping": true, "nslookup": true, "netstat": true, "get-date": true,
	}
	roGit = regexp.MustCompile(`(?i)^git\s+(status|log|diff|show|rev-parse|ls-files|remote\s+-v|branch(\s+--list|\s+-a|\s+-v)?|describe|blame)\b`)
)

var reNoopRedir = regexp.MustCompile(`(?i)\d?>&\d|\d?>>?\s*(\$null|/dev/null|nul)\b`)

func readOnlyOK(cmd string) bool {
	cmd = reNoopRedir.ReplaceAllString(cmd, " ")
	if reWriteVerb.MatchString(cmd) {
		return false
	}
	for _, seg := range reSegSplit.Split(cmd, -1) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		seg = reAssign.ReplaceAllString(seg, "")
		seg = strings.TrimLeft(seg, "&( \t")
		if roGit.MatchString(seg) {
			continue
		}
		first := strings.ToLower(strings.Fields(seg + " x")[0])
		first = strings.Trim(first, `"'`)
		if strings.HasPrefix(first, "get-") || strings.HasPrefix(first, "select-") || strings.HasPrefix(first, "format-") || roWords[first] {
			continue
		}
		if strings.HasPrefix(first, "{") || strings.HasPrefix(first, "}") { // script block fragments
			continue
		}
		return false
	}
	return true
}

func pathTokens(cmd string) []string {
	var out []string
	for _, m := range rePathTok.FindAllString(cmd, -1) {
		out = append(out, strings.TrimRight(m, `.,`))
	}
	if runtime.GOOS != "windows" {
		for _, m := range reUnixTok.FindAllStringSubmatch(cmd, -1) {
			out = append(out, m[1])
		}
	}
	return out
}

// Classify returns a verdict for a shell command inside a task:
// "ok", "ask" (needs owner approval), "block", "scope" (refused: outside task folders) or "need-write".
func (p *Policy) Classify(cmd string, t *Task) (verdict, reason string) {
	for _, r := range blockRules {
		if r.re.MatchString(cmd) {
			return "block", r.why
		}
	}
	p.mu.RLock()
	for _, r := range p.blockRes {
		if r.MatchString(cmd) {
			p.mu.RUnlock()
			return "block", "Mirror's own ports cannot be called from inside a task"
		}
	}
	tmp := p.tmp
	p.mu.RUnlock()

	writes := reWriteVerb.MatchString(reNoopRedir.ReplaceAllString(cmd, " "))
	for _, tok := range pathTokens(cmd) {
		if strings.HasPrefix(tok, "/dev/") {
			continue
		}
		n := normPath(tok)
		if n == "" {
			continue
		}
		if p.Secret(n) {
			return "block", fmt.Sprintf("%s is protected and cannot be accessed", tok)
		}
		lvl := p.Level(n)
		if lvl == LvlLocked {
			if writes {
				return "block", fmt.Sprintf("%s is a locked system area and cannot be changed", tok)
			}
			continue // reading system files / running system tools is fine
		}
		inScope := tmp != "" && within(n, tmp)
		for _, root := range t.Paths {
			if within(n, normPath(root)) {
				inScope = true
			}
		}
		if !inScope {
			return "scope", fmt.Sprintf("%s is outside this task's folders (%s). Start a task that includes it", tok, strings.Join(t.Paths, ", "))
		}
	}
	if !t.Write && !readOnlyOK(cmd) {
		return "need-write", "this task is read-only and the command may change things. Start a task with write=true (work-zone folders start instantly)"
	}
	for _, r := range dangerRules {
		if r.re.MatchString(cmd) {
			return "ask", r.why
		}
	}
	for _, r := range riskyRules {
		if r.re.MatchString(cmd) {
			if p.Mode() == "handsoff" {
				return "ok", ""
			}
			return "ask", r.why
		}
	}
	return "ok", ""
}

// ExplicitLevel reports a zone set exactly on this path.
func (p *Policy) ExplicitLevel(path string) (string, bool) {
	n := normPath(path)
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, z := range p.zones {
		if z.path == n {
			return z.level, true
		}
	}
	return "", false
}

// Explain describes in plain terms what an AI may do with a path.
func (p *Policy) Explain(path string) map[string]any {
	n := normPath(path)
	lvl := p.Level(n)
	out := map[string]any{"path": n, "level": lvl}
	if p.Secret(n) {
		out["read"] = "never"
		out["write"] = "never"
		out["why"] = "Private: hidden from every AI."
		return out
	}
	out["read"] = "yes"
	if lvl == LvlGate {
		out["read"] = "ask you first"
	}
	dec, reason := p.TaskDecision([]string{n}, true)
	switch dec {
	case "deny":
		out["write"] = "never"
	case "ask":
		out["write"] = "ask you first"
	default:
		out["write"] = "yes, automatically (with backup)"
	}
	out["why"] = reason
	return out
}
