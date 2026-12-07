package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// ProcInfo is one running program on the PC.
type ProcInfo struct {
	PID       int    `json:"pid"`
	Name      string `json:"name"`
	MemMB     int    `json:"memory_mb"`
	Protected string `json:"protected,omitempty"` // why it cannot be stopped from Mirror
}

var (
	// Windows needs these; stopping one crashes or locks the PC.
	coreProcs = map[string]bool{
		"system": true, "system idle process": true, "idle": true, "registry": true, "smss": true, "csrss": true,
		"wininit": true, "winlogon": true, "services": true, "lsass": true, "lsaiso": true, "svchost": true,
		"fontdrvhost": true, "dwm": true, "memcompression": true, "memory compression": true, "secure system": true,
		"msmpeng": true, "nissrv": true, "securityhealthservice": true, "csrss.exe": true,
	}
	// Mirror and the links it depends on. Mirror is never controlled from the AI or from this list.
	mirrorProcs = map[string]bool{"mirror": true, "mirrord": true, "tailscaled": true, "tailscale-ipn": true, "tailscale": true, "cloudflared": true}
)

// Mirror's own process numbers are looked up once: on Windows each os.Getppid call walks the whole process
// table, which made listing 50 programs take more than 20 seconds on a PC with security software.
var self struct {
	once      sync.Once
	pid, ppid int
}

func selfIDs() (int, int) {
	self.once.Do(func() { self.pid, self.ppid = os.Getpid(), os.Getppid() })
	return self.pid, self.ppid
}

func procKey(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.TrimSuffix(n, ".exe")
}

// protectedProc says why a process may not be stopped from Mirror ("" means it may).
func protectedProc(p ProcInfo) string {
	k := procKey(p.Name)
	pid, ppid := selfIDs()
	switch {
	case p.PID <= 4 || coreProcs[k]:
		return "Windows needs this"
	case p.PID == pid || p.PID == ppid || mirrorProcs[k]:
		return "Mirror needs this"
	}
	return ""
}

// parseTasklist reads `tasklist /FO CSV /NH`: "name","pid","session","session#","12,345 K".
func parseTasklist(b []byte) []ProcInfo {
	var out []ProcInfo
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	recs, _ := r.ReadAll()
	for _, f := range recs {
		if len(f) < 5 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(f[1]))
		if err != nil {
			continue
		}
		kb := 0
		for _, c := range f[4] {
			if unicode.IsDigit(c) {
				kb = kb*10 + int(c-'0')
			}
		}
		out = append(out, ProcInfo{PID: pid, Name: strings.TrimSpace(f[0]), MemMB: kb / 1024})
	}
	return out
}

// parsePS reads `ps -eo pid=,rss=,comm=` (used when testing off Windows).
func parsePS(b []byte) []ProcInfo {
	var out []ProcInfo
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Fields(ln)
		if len(f) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		kb, e2 := strconv.Atoi(f[1])
		if e1 != nil || e2 != nil {
			continue
		}
		out = append(out, ProcInfo{PID: pid, Name: strings.Join(f[2:], " "), MemMB: kb / 1024})
	}
	return out
}

func listProcs() ([]ProcInfo, error) {
	ps, err := platformProcs()
	if err != nil {
		return nil, fmt.Errorf("could not list programs: %v", err)
	}
	for i := range ps {
		ps[i].Protected = protectedProc(ps[i])
	}
	return ps, nil
}

// procList answers list_processes and the dashboard: biggest memory users first, optional name filter.
func (l *Local) procList(args map[string]any) (map[string]any, error) {
	ps, err := listProcs()
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(argStr(args, "name")))
	if q == "" {
		q = strings.ToLower(strings.TrimSpace(argStr(args, "q")))
	}
	var keep []ProcInfo
	for _, p := range ps {
		if q == "" || strings.Contains(strings.ToLower(p.Name), q) {
			keep = append(keep, p)
		}
	}
	sort.SliceStable(keep, func(i, j int) bool { return keep[i].MemMB > keep[j].MemMB })
	top := argPos(args, "top", 60)
	if top > 300 {
		top = 300
	}
	total := len(keep)
	if len(keep) > top {
		keep = keep[:top]
	}
	return map[string]any{"processes": keep, "total": total, "shown": len(keep)}, nil
}

// errNeedForce means a program has no window to close, so only a hard stop will end it.
var errNeedForce = errors.New("it has no window to close")

// killFn stops a program; tests replace it.
var killFn = killProcess

// procStop stops one program by number. The name must match when given, so a recycled number never
// stops the wrong program.
func (l *Local) procStop(args map[string]any) (map[string]any, error) {
	pid := argInt(args, "pid", 0)
	if pid <= 0 {
		return nil, fmt.Errorf("pid is required (see list_processes)")
	}
	ps, err := listProcs()
	if err != nil {
		return nil, err
	}
	var p *ProcInfo
	for i := range ps {
		if ps[i].PID == pid {
			p = &ps[i]
		}
	}
	if p == nil {
		return nil, fmt.Errorf("no program with number %d is running (it may have already closed)", pid)
	}
	if want := argStr(args, "name"); want != "" && procKey(want) != procKey(p.Name) {
		return nil, fmt.Errorf("program %d is %s, not %s. List programs again and use the current number", pid, p.Name, want)
	}
	if p.Protected != "" {
		return nil, fmt.Errorf("%s cannot be stopped from here (%s)", p.Name, strings.ToLower(p.Protected))
	}
	force := argBool(args, "force", false)
	err = killFn(pid, force)
	if errors.Is(err, errNeedForce) {
		// Background programs have no window to close. The owner pressing Stop means stop; the AI must ask for force.
		if !argBool(args, "owner_force", false) {
			return nil, fmt.Errorf("%s has no window to close, so it will not stop politely. Use force=true (the owner is asked first)", p.Name)
		}
		force, err = true, killFn(pid, true)
	}
	if err != nil {
		return nil, fmt.Errorf("could not stop %s: %v", p.Name, err)
	}
	return map[string]any{"stopped": p.Name, "pid": pid, "force": force}, nil
}

// parseSchtasksStatus reads the Status column of `schtasks /Query /FO CSV /NH` output.
func parseSchtasksStatus(out string) string {
	r := csv.NewReader(strings.NewReader(strings.TrimSpace(out)))
	r.FieldsPerRecord = -1
	rec, err := r.Read()
	if err != nil || len(rec) < 3 {
		return ""
	}
	return strings.TrimSpace(rec[2])
}
