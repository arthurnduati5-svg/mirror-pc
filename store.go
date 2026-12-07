package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Task struct {
	ID         string    `json:"id"`
	Goal       string    `json:"goal"`
	Paths      []string  `json:"paths"`
	Write      bool      `json:"write"`
	State      string    `json:"state"` // pending | active | denied | expired | ended
	Created    time.Time `json:"created"`
	Expires    time.Time `json:"expires"`
	Minutes    int       `json:"minutes"`
	Reason     string    `json:"reason,omitempty"` // why approval was needed / why denied
	ApprovalID string    `json:"approval_id,omitempty"`
	Ops        int       `json:"ops"`
	Client     string    `json:"client,omitempty"`
	SnapNote   string    `json:"snap_note,omitempty"`
	Snapshot   bool      `json:"snapshot"`
	PC         bool      `json:"pc,omitempty"` // a whole-PC session: every drive, one clear approval, short time limit
}

type Approval struct {
	ID      string    `json:"id"`
	TaskID  string    `json:"task_id"`
	Kind    string    `json:"kind"` // task | command
	Summary string    `json:"summary"`
	Detail  string    `json:"detail"`
	CmdHash string    `json:"cmd_hash,omitempty"`
	Nonce   string    `json:"nonce"`
	Created time.Time `json:"created"`
	Decided time.Time `json:"decided,omitempty"`
	State   string    `json:"state"` // pending | approved | denied | expired
	Used    bool      `json:"used"`
	Remind  bool      `json:"reminded"`
}

type storeData struct {
	Tasks     map[string]*Task     `json:"tasks"`
	Approvals map[string]*Approval `json:"approvals"`
	Paused    bool                 `json:"paused"`
}

// grant is a remembered Yes: the same AI link may start jobs on these folders without a new box until it runs out.
type grant struct {
	Paths  []string
	Write  bool
	Link   string
	Until  time.Time
	Reason string
}

type Store struct {
	grants  []grant
	mu      sync.Mutex
	app     *App
	d       storeData
	path    string
	changed chan struct{}
}

func NewStore(app *App, dir string) *Store {
	s := &Store{app: app, path: filepath.Join(dir, "state.json"), changed: make(chan struct{})}
	s.d = storeData{Tasks: map[string]*Task{}, Approvals: map[string]*Approval{}}
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, &s.d)
		if s.d.Tasks == nil {
			s.d.Tasks = map[string]*Task{}
		}
		if s.d.Approvals == nil {
			s.d.Approvals = map[string]*Approval{}
		}
	}
	return s
}

// save persists state and wakes long-pollers. Caller holds s.mu.
func (s *Store) save() {
	b, _ := json.Marshal(s.d)
	_ = atomicWrite(s.path, b)
	close(s.changed)
	s.changed = make(chan struct{})
}

func cmdHash(taskID, cmd string) string {
	h := sha256.Sum256([]byte(taskID + "\x00" + cmd))
	return hex.EncodeToString(h[:])
}

func clampMinutes(m, def, max int) int {
	if m <= 0 {
		m = def
	}
	if m > max {
		m = max
	}
	return m
}

// refresh applies expiry rules. Caller holds s.mu. Returns true if anything changed.
func (s *Store) refresh() bool {
	now := time.Now()
	ttl := time.Duration(s.app.cfg().ApprovalTTLMin) * time.Minute
	ch := false
	for _, a := range s.d.Approvals {
		if a.State == "pending" && now.Sub(a.Created) > ttl {
			a.State = "expired"
			ch = true
			if t := s.d.Tasks[a.TaskID]; t != nil && t.State == "pending" && a.Kind == "task" {
				t.State, t.Reason = "denied", "the owner did not respond in time"
			}
			s.app.audit.Log("approval.expired", map[string]any{"approval": a.ID})
		}
	}
	for _, t := range s.d.Tasks {
		if t.State == "active" && now.After(t.Expires) {
			t.State = "expired"
			ch = true
			s.app.audit.Log("task.expired", map[string]any{"task": t.ID})
		}
	}
	return ch
}

func (s *Store) Paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Paused
}

// SetPaused pauses everything: all active tasks end immediately.
func (s *Store) SetPaused(p bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Paused = p
	if p {
		s.grants = nil
		go s.app.ex.Exec("kill_jobs", nil, map[string]any{"all": true}, s.app.polSnap())
		for _, t := range s.d.Tasks {
			if t.State == "active" || t.State == "pending" {
				t.State, t.Reason = "ended", "paused by the owner"
			}
		}
		for _, a := range s.d.Approvals {
			if a.State == "pending" {
				a.State = "denied"
			}
		}
	}
	s.app.audit.Log("pause", map[string]any{"paused": p})
	s.save()
}

// NewTask creates a task. It is active immediately, pending an approval, or denied.
func (s *Store) NewTask(goal string, paths []string, write bool, minutes int, client string) (*Task, *Approval) {
	return s.newTask(goal, paths, write, minutes, client, false)
}

// maxPCMinutes is the longest a whole-PC session may last.
const maxPCMinutes = 120

func (s *Store) newTask(goal string, paths []string, write bool, minutes int, client string, pc bool) (*Task, *Approval) {
	c := s.app.cfg()
	decision, reason := s.app.pol.TaskDecision(paths, write)
	t := &Task{ID: "t_" + newToken(6), Goal: goal, Paths: paths, Write: write, Created: time.Now(),
		Minutes: clampMinutes(minutes, c.DefaultMinutes, c.MaxMinutes), Client: client, PC: pc}
	if pc {
		// Whole-PC sessions always ask, whatever the folder levels say; folder levels still apply inside them.
		if !(decision == "deny" && strings.Contains(reason, "secret zone")) {
			decision, reason = "ask", "whole-PC session: the AI can see every drive except Private folders"
		}
		if t.Minutes > maxPCMinutes {
			t.Minutes = maxPCMinutes
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	remembered := false
	if decision == "ask" && !pc && c.rememberMinutes() > 0 && s.grantEligible(paths) {
		if g := s.findGrant(paths, write, linkOf(client)); g != nil {
			decision, reason, remembered = "auto", "", true
		}
	}
	if s.d.Paused {
		t.State, t.Reason = "denied", "Mirror is paused by the owner"
		s.d.Tasks[t.ID] = t
		s.save()
		return t, nil
	}
	var ap *Approval
	switch decision {
	case "deny":
		t.State, t.Reason = "denied", reason
	case "auto":
		t.State = "active"
		t.Expires = t.Created.Add(time.Duration(t.Minutes) * time.Minute)
		if remembered {
			t.Reason = "covered by your earlier Yes"
		}
	default:
		t.State, t.Reason = "pending", reason
		ap = &Approval{ID: "a_" + newToken(5), TaskID: t.ID, Kind: "task", Nonce: newToken(16), Created: time.Now(), State: "pending",
			Summary: truncate(goal, 140),
			Detail: fmt.Sprintf("%s\n\nFolders: %s\nAccess: %s\nTime: %d min\nWhy you're asked: %s", truncate(goal, 300), strings.Join(paths, ", "),
				map[bool]string{true: "read and change files", false: "read only"}[write], t.Minutes, reason)}
		if m := c.rememberMinutes(); m > 0 && s.grantEligible(paths) {
			ap.Detail += fmt.Sprintf("\n\nYour Yes also covers these folders for this AI for %d min, so it will not ask again for the same work. You can change this in Settings.", m)
		}
		if pc {
			ap.Summary = "Whole PC: " + truncate(goal, 120)
			ap.Detail = fmt.Sprintf("WHOLE-PC SESSION\n\n%s\n\nThe AI can see every drive, except folders you made Private.\nAccess: %s\nTime: %d min\nCommands it runs cannot be undone automatically.\nYou can stop it any time: dashboard, Live.", truncate(goal, 300),
				map[bool]string{true: "read and change files, run and stop programs", false: "read only"}[write], t.Minutes)
		}
		t.ApprovalID = ap.ID
		s.d.Approvals[ap.ID] = ap
	}
	s.d.Tasks[t.ID] = t
	s.app.audit.Log("task.new", map[string]any{"task": t.ID, "goal": goal, "paths": paths, "write": write, "state": t.State, "reason": t.Reason, "client": client, "pc": pc, "remembered": remembered})
	s.save()
	if ap != nil {
		go s.app.noti.Approval(ap, false)
	}
	cp := *t
	return &cp, ap
}

func (s *Store) friendlyState(t *Task) error {
	switch t.State {
	case "pending":
		return fmt.Errorf("this task is waiting for the owner's approval (they have been notified with a sound). Don't ask the user to do anything: call task_status with wait_seconds=30 until it turns active")
	case "denied":
		return fmt.Errorf("the owner declined this task (%s). Tell the user and propose a smaller scope if useful", t.Reason)
	case "expired":
		return fmt.Errorf("this task's time ran out. Call start_task again with the same scope to continue")
	case "ended":
		return fmt.Errorf("this task was ended (%s). Call start_task to begin a new one", t.Reason)
	}
	return nil
}

// Active returns a copy of an active task and counts one operation.
func (s *Store) Active(id string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refresh() {
		s.save()
	}
	if s.d.Paused {
		return nil, fmt.Errorf("Mirror is paused by its owner right now. Tell the user; nothing can run until they resume it")
	}
	t := s.d.Tasks[id]
	if t == nil {
		return nil, fmt.Errorf("unknown task id %q. Call start_task first (read-only tasks start instantly)", id)
	}
	if err := s.friendlyState(t); err != nil {
		return nil, err
	}
	if t.Ops >= s.app.cfg().MaxOps {
		return nil, fmt.Errorf("this task reached its operation limit (%d). Call start_task again to continue", t.Ops)
	}
	t.Ops++
	cp := *t
	return &cp, nil
}

func (s *Store) Get(id string) (*Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refresh() {
		s.save()
	}
	t := s.d.Tasks[id]
	if t == nil {
		return nil, false
	}
	cp := *t
	return &cp, true
}

func (s *Store) MarkSnapshot(id, note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.d.Tasks[id]; t != nil {
		t.Snapshot, t.SnapNote = true, note
		s.save()
	}
}

func (s *Store) End(id, why string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.d.Tasks[id]
	if t == nil || (t.State != "active" && t.State != "pending") {
		return false
	}
	t.State, t.Reason = "ended", why
	go s.app.ex.Exec("kill_jobs", nil, map[string]any{"task": id}, s.app.polSnap())
	s.app.audit.Log("task.end", map[string]any{"task": id, "why": why, "ops": t.Ops})
	s.save()
	return true
}

// EndForClient ends every running or waiting job that came in through the named link (client is "<link name> · <app>").
func (s *Store) EndForClient(linkName, why string) int {
	var ids []string
	s.mu.Lock()
	for id, t := range s.d.Tasks {
		if (t.State == "active" || t.State == "pending") && (t.Client == linkName || strings.HasPrefix(t.Client, linkName+" · ")) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	n := 0
	for _, id := range ids {
		if s.End(id, why) {
			n++
		}
	}
	return n
}

// Decide records the owner's decision. The nonce must match unless trusted is true (a dialog on the PC).
func (s *Store) Decide(id, nonce string, approve, trusted bool) error {
	apply, err := s.decide(id, nonce, approve, trusted)
	if err != nil {
		return err
	}
	if apply != nil {
		apply()
	}
	return nil
}

func (s *Store) decide(id, nonce string, approve, trusted bool) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	a := s.d.Approvals[id]
	if a == nil {
		return nil, fmt.Errorf("unknown approval")
	}
	if !trusted && subtle.ConstantTimeCompare([]byte(nonce), []byte(a.Nonce)) != 1 {
		return nil, fmt.Errorf("invalid or used link")
	}
	if a.State != "pending" {
		return nil, fmt.Errorf("already %s", a.State)
	}
	var apply func()
	if a.Kind == "config" {
		apply = s.app.takeApply(id)
		if approve && apply == nil {
			a.State = "expired"
			s.save()
			return nil, fmt.Errorf("this change expired; make it again from the dashboard")
		}
		if !approve {
			apply = nil
		}
	}
	a.Decided = time.Now()
	t := s.d.Tasks[a.TaskID]
	if approve {
		a.State = "approved"
		if a.Kind == "task" && t != nil && t.State == "pending" {
			t.State = "active"
			t.Expires = time.Now().Add(time.Duration(t.Minutes) * time.Minute)
			if m := s.app.cfg().rememberMinutes(); m > 0 && !t.PC && s.grantEligible(t.Paths) {
				s.addGrant(grant{Paths: t.Paths, Write: t.Write, Link: linkOf(t.Client), Until: time.Now().Add(time.Duration(m) * time.Minute), Reason: truncate(t.Goal, 80)})
			}
		}
	} else {
		a.State = "denied"
		if a.Kind == "task" && t != nil && t.State == "pending" {
			t.State, t.Reason = "denied", "the owner said no"
		}
	}
	s.app.audit.Log("approval.decided", map[string]any{"approval": id, "task": a.TaskID, "kind": a.Kind, "approved": approve})
	s.save()
	return apply, nil
}

// NewConfigApproval asks the owner to confirm a change that widens what the AI may do.
func (s *Store) NewConfigApproval(summary, detail string) *Approval {
	ap := &Approval{ID: "a_" + newToken(5), Kind: "config", Nonce: newToken(16), Created: time.Now(), State: "pending",
		Summary: summary, Detail: detail}
	s.mu.Lock()
	s.d.Approvals[ap.ID] = ap
	s.app.audit.Log("approval.config", map[string]any{"approval": ap.ID, "summary": summary})
	s.save()
	s.mu.Unlock()
	go s.app.noti.Approval(ap, false)
	cp := *ap
	return &cp
}

// RequestCommand opens (or reuses) a per-command approval.
func (s *Store) RequestCommand(t *Task, cmd, reason string) *Approval {
	h := cmdHash(t.ID, cmd)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.d.Approvals {
		if a.CmdHash == h && a.State == "pending" {
			cp := *a
			return &cp
		}
	}
	ap := &Approval{ID: "a_" + newToken(5), TaskID: t.ID, Kind: "command", CmdHash: h, Nonce: newToken(16),
		Created: time.Now(), State: "pending", Summary: reason + ": " + truncate(cmd, 100),
		Detail: fmt.Sprintf("Task: %s\nCommand (%s):\n%s", t.Goal, reason, truncate(cmd, 1500))}
	s.d.Approvals[ap.ID] = ap
	s.app.audit.Log("approval.command", map[string]any{"approval": ap.ID, "task": t.ID, "reason": reason, "cmd": truncate(cmd, 300)})
	s.save()
	go s.app.noti.Approval(ap, false)
	cp := *ap
	return &cp
}

// ConsumeCommand returns true once if the exact command was approved (single use, valid for the approval TTL).
func (s *Store) ConsumeCommand(taskID, cmd string) bool {
	h := cmdHash(taskID, cmd)
	ttl := time.Duration(s.app.cfg().ApprovalTTLMin) * time.Minute
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.d.Approvals {
		if a.CmdHash == h && a.State == "approved" && !a.Used && time.Since(a.Decided) < ttl {
			a.Used = true
			s.save()
			return true
		}
	}
	return false
}

func (s *Store) CommandState(taskID, cmd string) string {
	h := cmdHash(taskID, cmd)
	s.mu.Lock()
	defer s.mu.Unlock()
	st := ""
	for _, a := range s.d.Approvals {
		if a.CmdHash == h && !a.Used {
			if a.State == "pending" {
				return "pending"
			}
			st = a.State
			if a.State == "denied" || a.State == "expired" {
				a.Used = true // report once, then allow a fresh request
				s.save()
			}
		}
	}
	return st
}

func (s *Store) Approval(id string) (*Approval, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh()
	a := s.d.Approvals[id]
	if a == nil {
		return nil, false
	}
	cp := *a
	return &cp, true
}

func (s *Store) Pending() []*Approval {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refresh() {
		s.save()
	}
	var out []*Approval
	for _, a := range s.d.Approvals {
		if a.State == "pending" {
			cp := *a
			cp.Nonce = "" // never leave the process through lists
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

func (s *Store) Tasks() []*Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refresh() {
		s.save()
	}
	var out []*Task
	for _, t := range s.d.Tasks {
		cp := *t
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

// PendingFor lists pending approvals for one task (without nonces).
func (s *Store) PendingFor(taskID string) []map[string]string {
	var out []map[string]string
	for _, a := range s.Pending() {
		if a.TaskID == taskID {
			out = append(out, map[string]string{"approval_id": a.ID, "kind": a.Kind, "summary": a.Summary})
		}
	}
	return out
}

// Wait blocks until something changes or the timeout passes.
func (s *Store) Wait(d time.Duration) {
	s.mu.Lock()
	ch := s.changed
	s.mu.Unlock()
	select {
	case <-ch:
	case <-time.After(d):
	}
}

// Sweep sends reminders and expires old items. Runs on a slow timer; touches no files outside Mirror.
func (s *Store) Sweep() {
	remind := time.Duration(s.app.cfg().RemindMin) * time.Minute
	var due []*Approval
	s.mu.Lock()
	if s.refresh() {
		s.save()
	}
	for _, a := range s.d.Approvals {
		if a.State == "pending" && !a.Remind && time.Since(a.Created) >= remind {
			a.Remind = true
			cp := *a
			due = append(due, &cp)
		}
	}
	if len(due) > 0 {
		s.save()
	}
	// forget old finished records
	cut := time.Now().Add(-14 * 24 * time.Hour)
	for id, t := range s.d.Tasks {
		if t.State != "active" && t.State != "pending" && t.Created.Before(cut) {
			delete(s.d.Tasks, id)
		}
	}
	for id, a := range s.d.Approvals {
		if a.State != "pending" && a.Created.Before(cut) {
			delete(s.d.Approvals, id)
		}
	}
	s.mu.Unlock()
	for _, a := range due {
		s.app.noti.Approval(a, true)
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// linkOf is the link name inside a client label ("<link> · <app>").
func linkOf(client string) string {
	if i := strings.Index(client, " · "); i >= 0 {
		return client[:i]
	}
	return client
}

// grantEligible says whether a Yes for these folders may be remembered: never for production folders, whole drives,
// or when the owner chose Ask-every-time mode. Whole-PC sessions are excluded by the caller.
func (s *Store) grantEligible(paths []string) bool {
	if len(paths) == 0 || s.app.pol.Mode() == "cautious" {
		return false
	}
	for _, raw := range paths {
		n := normPath(raw)
		if n == "" || isRoot(n) {
			return false
		}
		if lvl := s.app.pol.Level(n); lvl == LvlProd || lvl == LvlSecret {
			return false
		}
	}
	return true
}

// addGrant remembers a Yes (the caller holds s.mu).
func (s *Store) addGrant(g grant) {
	now := time.Now()
	keep := s.grants[:0]
	for _, x := range s.grants {
		if x.Until.After(now) {
			keep = append(keep, x)
		}
	}
	s.grants = append(keep, g)
}

// findGrant returns a live grant that covers every path, with at least the access asked for, for the same link.
func (s *Store) findGrant(paths []string, write bool, link string) *grant {
	now := time.Now()
	for i := range s.grants {
		g := &s.grants[i]
		if !g.Until.After(now) || g.Link != link || (write && !g.Write) {
			continue
		}
		all := true
		for _, p := range paths {
			covered := false
			for _, gp := range g.Paths {
				if within(normPath(p), normPath(gp)) {
					covered = true
				}
			}
			if !covered {
				all = false
			}
		}
		if all {
			return g
		}
	}
	return nil
}

// Grants lists live remembered Yes answers for the dashboard.
func (s *Store) Grants() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var out []map[string]any
	for _, g := range s.grants {
		if g.Until.After(now) {
			out = append(out, map[string]any{"paths": g.Paths, "write": g.Write, "link": g.Link, "until": g.Until.Unix(), "why": g.Reason})
		}
	}
	return out
}

// ForgetGrants drops remembered Yes answers (all, or only one link's).
func (s *Store) ForgetGrants(link string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keep []grant
	for _, g := range s.grants {
		if link != "" && g.Link != link {
			keep = append(keep, g)
		}
	}
	s.grants = keep
}
