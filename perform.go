package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// PolSnap is the slice of policy a worker needs to enforce zones on its side.
type PolSnap struct {
	Zones        []ZoneCfg `json:"zones"`
	SecretNames  []string  `json:"secret_names"`
	Mode         string    `json:"mode"`
	DefaultLevel string    `json:"default_level"`
}

func (a *App) polSnap() PolSnap {
	c := a.cfg()
	return PolSnap{Zones: c.Zones, SecretNames: c.SecretNames, Mode: c.Mode, DefaultLevel: c.DefaultLevel}
}

// Executor performs the actual work on the PC. In standard mode it runs in-process;
// in hardened mode it runs in a separate, normal-rights worker process.
type Executor interface {
	Exec(op string, t *Task, args map[string]any, ps PolSnap) (map[string]any, error)
}

// Local does the work in this process.
type Local struct {
	bk       *Backups
	snapMu   sync.Mutex
	snapDone map[string]string
	jobs     jobTable
	mu       sync.Mutex
	pc       *Policy
	ps       PolSnap
}

func (l *Local) policy(ps PolSnap) *Policy {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pc != nil && reflect.DeepEqual(l.ps, ps) {
		return l.pc
	}
	l.pc = NewPolicy(&Config{Zones: ps.Zones, SecretNames: ps.SecretNames, Mode: ps.Mode, DefaultLevel: ps.DefaultLevel})
	l.ps = ps
	return l.pc
}

// ensureSnap takes the folder snapshot ONCE per task, before the first change of any kind,
// so that undo can always return to the state the task started from.
func (l *Local) ensureSnap(pol *Policy, t *Task) string {
	if t == nil || !t.Write {
		return ""
	}
	for _, r := range t.Paths {
		if isRoot(normPath(r)) { // a whole drive cannot be copied: say so instead of walking it
			return "whole-PC session: commands cannot be undone automatically (file tools still can)"
		}
	}
	l.snapMu.Lock()
	defer l.snapMu.Unlock()
	if note, ok := l.snapDone[t.ID]; ok {
		return note
	}
	note, err := l.bk.Snapshot(t.ID, t.Paths, pol.Secret)
	if err != nil {
		note = "snapshot failed: " + err.Error()
	}
	if l.snapDone == nil {
		l.snapDone = map[string]string{}
	}
	l.snapDone[t.ID] = note
	return note
}

func (l *Local) Exec(op string, t *Task, args map[string]any, ps PolSnap) (map[string]any, error) {
	pol := l.policy(ps)
	switch op {
	case "write_file", "edit_file", "make_dir", "delete_path", "run":
		l.ensureSnap(pol, t)
	}
	switch op {
	case "list_dir":
		return l.listDir(pol, t, args)
	case "read_file":
		return l.readFile(pol, t, args)
	case "search_files":
		return l.search(pol, t, args)
	case "write_file":
		return l.writeFile(pol, t, args)
	case "edit_file":
		return l.editFile(pol, t, args)
	case "make_dir":
		return l.makeDir(pol, t, args)
	case "delete_path":
		return l.deletePath(pol, t, args)
	case "run":
		return l.run(pol, t, args)
	case "run_result":
		return l.runResult(pol, t, args)
	case "jobs":
		return map[string]any{"jobs": l.jobs.list()}, nil
	case "kill_job":
		return map[string]any{"stopped": l.jobs.killOne(argStr(args, "id"))}, nil
	case "procs":
		return l.procList(args)
	case "kill_proc":
		return l.procStop(args)
	case "kill_jobs":
		return map[string]any{"killed": l.jobs.kill(argStr(args, "task"), argBool(args, "all", false))}, nil
	case "system_info":
		return l.sysInfo(t)
	case "undo":
		r, d, err := l.bk.Undo(t.ID, pol.Secret)
		return map[string]any{"restored": r, "removed": d}, err
	case "end_info":
		out := map[string]any{"undo_available": l.bk.Count(t.ID) > 0}
		if ch := l.bk.Changes(t.ID, pol.Secret); len(ch) > 0 {
			sort.Strings(ch)
			if len(ch) > 40 {
				ch = append(ch[:40], fmt.Sprintf("… and %d more", len(ch)-40))
			}
			out["files_changed"] = ch
		}
		return out, nil
	case "purge":
		l.bk.Purge(argInt(args, "days", 14))
		return map[string]any{}, nil
	case "notify":
		(&Notifier{}).osLocal(argStr(args, "title"), argStr(args, "body"), argStr(args, "url"),
			argBool(args, "sound", false), argStr(args, "sound_file"))
		return map[string]any{}, nil
	case "browse":
		return l.browse(pol, args)
	case "ping":
		return map[string]any{"pong": true, "os": runtime.GOOS}, nil
	}
	return nil, fmt.Errorf("unknown operation %q", op)
}

func (l *Local) scopePath(pol *Policy, t *Task, args map[string]any, key string, write bool) (string, error) {
	p := argStr(args, key)
	if p == "" && len(t.Paths) > 0 && key == "path" {
		p = t.Paths[0]
	}
	if p == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	if !filepath.IsAbs(expandEnv(p)) {
		p = filepath.Join(t.Paths[0], p)
	}
	if _, err := pol.CheckAccess(t, p, write); err != nil {
		return "", err
	}
	return absPath(p), nil
}

func (l *Local) listDir(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	root, err := l.scopePath(pol, t, args, "path", false)
	if err != nil {
		return nil, err
	}
	max := argPos(args, "max_entries", 300)
	recursive := argBool(args, "recursive", false)
	var entries []map[string]any
	truncated := false
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		des, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, d := range des {
			p := filepath.Join(dir, d.Name())
			if pol.Secret(p) {
				continue
			}
			if len(entries) >= max {
				truncated = true
				return
			}
			info, _ := d.Info()
			e := map[string]any{"path": p, "type": "file"}
			if d.IsDir() {
				e["type"] = "dir"
			}
			if info != nil {
				e["size"] = info.Size()
				e["modified"] = info.ModTime().Format(time.RFC3339)
			}
			entries = append(entries, e)
			if recursive && d.IsDir() && depth < 3 && !skipDirs[d.Name()] && d.Name() != ".git" {
				walk(p, depth+1)
			}
		}
	}
	walk(root, 1)
	return map[string]any{"path": root, "entries": entries, "truncated": truncated}, nil
}

func (l *Local) readFile(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	p, err := l.scopePath(pol, t, args, "path", false)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, _ := f.Stat()
	if st.IsDir() {
		return nil, fmt.Errorf("%s is a folder: use list_dir", p)
	}
	max := argPos(args, "max_bytes", 60000)
	if max > 200000 {
		max = 200000
	}
	off := int64(argInt(args, "offset", 0))
	buf := make([]byte, max)
	n, _ := f.ReadAt(buf, off)
	buf = buf[:n]
	enc := ""
	switch {
	case off == 0 && n >= 2 && ((buf[0] == 0xFF && buf[1] == 0xFE) || (buf[0] == 0xFE && buf[1] == 0xFF)):
		// Windows PowerShell's ">" and Out-File write UTF-16: show it as text instead of calling it binary
		enc = "utf-16"
		u := make([]uint16, 0, n/2)
		for i := 2; i+1 < n; i += 2 {
			if buf[0] == 0xFF {
				u = append(u, uint16(buf[i])|uint16(buf[i+1])<<8)
			} else {
				u = append(u, uint16(buf[i])<<8|uint16(buf[i+1]))
			}
		}
		buf = []byte(string(utf16.Decode(u)))
	case off == 0 && n >= 3 && buf[0] == 0xEF && buf[1] == 0xBB && buf[2] == 0xBF:
		buf = buf[3:] // an invisible UTF-8 byte-order mark confuses some AI apps
		enc = "utf-8-bom"
	}
	if enc == "" && bytes.IndexByte(buf[:min(n, 8192)], 0) >= 0 {
		return map[string]any{"path": p, "binary": true, "size": st.Size(), "note": "binary file: not shown"}, nil
	}
	out := map[string]any{"path": p, "size": st.Size(), "text": strings.ToValidUTF8(string(buf), "�")}
	if enc != "" {
		out["encoding"] = enc
	}
	if off+int64(n) < st.Size() {
		out["truncated"], out["next_offset"] = true, off+int64(n)
	}
	return out, nil
}

func (l *Local) search(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	root, err := l.scopePath(pol, t, args, "path", false)
	if err != nil {
		return nil, err
	}
	glob, needle := argStr(args, "name"), strings.ToLower(argStr(args, "contains"))
	max := argPos(args, "max_results", 100)
	var hits []map[string]any
	scanned := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || len(hits) >= max || scanned > 20000 {
			return fs.SkipAll
		}
		if d.IsDir() {
			if skipDirs[d.Name()] || d.Name() == ".git" || pol.Secret(p) {
				return filepath.SkipDir
			}
			return nil
		}
		if pol.Secret(p) || !d.Type().IsRegular() {
			return nil
		}
		scanned++
		if glob != "" {
			if ok, _ := filepath.Match(strings.ToLower(glob), strings.ToLower(d.Name())); !ok {
				return nil
			}
		}
		if needle == "" {
			hits = append(hits, map[string]any{"path": p})
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1<<20 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(b[:min(len(b), 8192)], 0) >= 0 {
			return nil
		}
		low := strings.ToLower(string(b))
		if i := strings.Index(low, needle); i >= 0 {
			line := 1 + strings.Count(low[:i], "\n")
			start := strings.LastIndex(low[:i], "\n") + 1
			end := i + len(needle)
			if e := strings.Index(low[end:], "\n"); e >= 0 {
				end += e
			} else {
				end = len(low)
			}
			hits = append(hits, map[string]any{"path": p, "line": line, "text": truncate(strings.ToValidUTF8(string(b[start:end]), "�"), 200)})
		}
		return nil
	})
	return map[string]any{"root": root, "matches": hits, "files_scanned": scanned}, nil
}

func (l *Local) writeFile(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	p, err := l.scopePath(pol, t, args, "path", true)
	if err != nil {
		return nil, err
	}
	content := argStr(args, "content")
	if len(content) > 5<<20 {
		return nil, fmt.Errorf("content too large (max 5 MB per write)")
	}
	if err := l.bk.BeforeWrite(t.ID, p); err != nil {
		return nil, err
	}
	if argBool(args, "create_dirs", true) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return nil, err
	}
	return map[string]any{"path": p, "bytes_written": len(content)}, nil
}

func (l *Local) editFile(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	p, err := l.scopePath(pol, t, args, "path", true)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	old, nw := argStr(args, "old"), argStr(args, "new")
	if old == "" {
		return nil, fmt.Errorf("old must not be empty")
	}
	all := argBool(args, "replace_all", false)
	n := strings.Count(string(b), old)
	if n == 0 {
		return nil, fmt.Errorf("the text to replace was not found in %s", p)
	}
	if n > 1 && !all {
		return nil, fmt.Errorf("the text matches %d places; include more surrounding text or set replace_all=true", n)
	}
	if err := l.bk.BeforeWrite(t.ID, p); err != nil {
		return nil, err
	}
	cnt := 1
	if all {
		cnt = -1
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, nw, cnt)), 0o644); err != nil {
		return nil, err
	}
	if !all {
		n = 1
	}
	return map[string]any{"path": p, "replacements": n}, nil
}

func (l *Local) makeDir(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	p, err := l.scopePath(pol, t, args, "path", true)
	if err != nil {
		return nil, err
	}
	if err := l.bk.BeforeWrite(t.ID, p); err != nil && !strings.Contains(err.Error(), "is a directory") {
		return nil, err
	}
	return map[string]any{"path": p}, os.MkdirAll(p, 0o755)
}

func (l *Local) deletePath(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	p, err := l.scopePath(pol, t, args, "path", true)
	if err != nil {
		return nil, err
	}
	for _, r := range t.Paths {
		if normPath(r) == normPath(p) || isRoot(p) {
			return nil, fmt.Errorf("cannot delete the task's own root folder")
		}
	}
	if err := l.bk.Trash(t.ID, p); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": p, "undo": "undo_task restores it"}, nil
}

func (l *Local) run(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	cmd := strings.TrimSpace(argStr(args, "command"))
	if cmd == "" {
		return nil, fmt.Errorf("command is required")
	}
	cwd, err := l.scopePath(pol, t, args, "cwd", false)
	if err != nil {
		if argStr(args, "cwd") != "" {
			return nil, err
		}
		cwd = absPath(t.Paths[0])
	}
	if st, e := os.Stat(cwd); e != nil || !st.IsDir() {
		cwd = absPath(t.Paths[0])
		if st, e := os.Stat(cwd); e != nil || !st.IsDir() {
			cwd = filepath.Dir(cwd)
		}
	}
	res := map[string]any{}
	if t.Write {
		note := l.ensureSnap(pol, t)
		res["snapshotted"] = true
		if note != "" {
			res["snap_note"] = note
		}
	}
	timeout := time.Duration(clampMinutes(argInt(args, "timeout_seconds", 600), 600, 3600)) * time.Second
	jb := startShell(t.ID, cmd, cwd, timeout)
	jb.command = cmd
	l.jobs.put(jb)
	out := l.awaitJob(pol, t, jb, runWait)
	for k, v := range res {
		out[k] = v
	}
	out["cwd"] = cwd
	return out, nil
}

func (l *Local) sysInfo(t *Task) (map[string]any, error) {
	host, _ := os.Hostname()
	u, _ := user.Current()
	name := ""
	if u != nil {
		name = u.Username
	}
	shell, _ := shellArgs("")
	return map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "host": host, "user": name, "cpus": runtime.NumCPU(),
		"shell": shell, "time": time.Now().Format(time.RFC3339), "mirror_version": version,
		"task_paths": t.Paths, "write": t.Write, "temp": os.TempDir()}, nil
}
