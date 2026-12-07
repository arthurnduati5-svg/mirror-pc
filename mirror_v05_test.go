package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDefaultWidens(t *testing.T) {
	cases := []struct {
		old, nu string
		want    bool
	}{
		{LvlLocked, LvlGate, true}, // the AI can now change files (after a Yes)
		{LvlGate, LvlLocked, true}, // the AI can now read without asking
		{LvlGate, LvlAsk, true},
		{LvlLocked, LvlAsk, true},
		{LvlSecret, LvlGate, true},
		{LvlSecret, LvlLocked, true},
		{LvlAsk, LvlLocked, false}, // loses the ability to change files
		{LvlAsk, LvlGate, false},
		{LvlLocked, LvlSecret, false},
		{LvlGate, LvlSecret, false},
		{"", LvlGate, false},
		{"", LvlLocked, true},
		{LvlGate, LvlGate, false},
	}
	for _, c := range cases {
		if got := defaultWidens(c.old, c.nu); got != c.want {
			t.Errorf("%q -> %q: widens=%v, want %v", c.old, c.nu, got, c.want)
		}
	}
}

// adminDo calls the dashboard API as a signed-in owner.
func adminDo(t *testing.T, a *App, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = a.cfg().AdminAddr
	req.Header.Set("X-Mirror", "1")
	req.AddCookie(&http.Cookie{Name: "mirror_admin", Value: adminTokenForTest(t, a)})
	rec := httptest.NewRecorder()
	a.adminMux().ServeHTTP(rec, req)
	var m map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	return rec.Code, m
}

func TestOtherFoldersWideningNeedsPCBox(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.c.Hardened = true
	a.c.DefaultLevel = LvlLocked
	// Read only -> Approval lets the AI change files after a Yes, so it must wait for the box on the PC.
	code, m := adminDo(t, a, "POST", "/admin/settings", `{"default_level":"gate"}`)
	if code != 202 || m["needs_confirmation"] != true {
		t.Fatalf("Read only -> Approval must ask on the PC: %d %v", code, m)
	}
	if a.cfg().DefaultLevel != LvlLocked {
		t.Fatal("changed before the owner said Yes")
	}
	// Approval -> Private narrows: instant.
	a.c.DefaultLevel = LvlGate
	code, _ = adminDo(t, a, "POST", "/admin/settings", `{"default_level":"secret"}`)
	if code != 200 || a.cfg().DefaultLevel != LvlSecret {
		t.Fatalf("narrowing should be instant: %d %q", code, a.cfg().DefaultLevel)
	}
}

func TestParseProcessLists(t *testing.T) {
	win := []byte("\"System Idle Process\",\"0\",\"Services\",\"0\",\"8 K\"\r\n\"chrome.exe\",\"4812\",\"Console\",\"1\",\"212,448 K\"\r\n\"Code.exe\",\"9120\",\"Console\",\"1\",\"1,048,576 K\"\r\nbroken line\r\n")
	ps := parseTasklist(win)
	if len(ps) != 3 || ps[1].Name != "chrome.exe" || ps[1].PID != 4812 || ps[1].MemMB != 207 || ps[2].MemMB != 1024 {
		t.Fatalf("tasklist parse: %+v", ps)
	}
	unix := []byte("    1  2048 systemd\n 4321 51200 my prog\nnot a line\n")
	ps = parsePS(unix)
	if len(ps) != 2 || ps[1].Name != "my prog" || ps[1].MemMB != 50 {
		t.Fatalf("ps parse: %+v", ps)
	}
}

func TestProtectedProcesses(t *testing.T) {
	for _, p := range []ProcInfo{{PID: 4, Name: "System"}, {PID: 700, Name: "svchost.exe"}, {PID: 12, Name: "LSASS.EXE"},
		{PID: 800, Name: "Mirror.exe"}, {PID: 801, Name: "mirrord.exe"}, {PID: 802, Name: "tailscaled.exe"}, {PID: 803, Name: "cloudflared"},
		{PID: os.Getpid(), Name: "anything"}} {
		if protectedProc(p) == "" {
			t.Errorf("%+v must be protected", p)
		}
	}
	for _, p := range []ProcInfo{{PID: 5000, Name: "notepad.exe"}, {PID: 5001, Name: "chrome.exe"}, {PID: 5002, Name: "node"}} {
		if why := protectedProc(p); why != "" {
			t.Errorf("%+v should be stoppable, got %q", p, why)
		}
	}
}

// sleeper starts a harmless program and reports when it has ended.
func sleeper(t *testing.T) (int, chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep command here")
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd.Process.Pid, done
}

func TestListAndStopProcessTools(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	pid, done := sleeper(t)
	w := start(t, a, true, work)["task_id"].(string)
	r := start(t, a, false, work)["task_id"].(string)

	res := call(t, a, "list_processes", map[string]any{"task_id": r, "name": "sleep"})
	found := false
	for _, x := range res["processes"].([]any) {
		if int(x.(map[string]any)["pid"].(float64)) == pid {
			found = true
		}
	}
	if !found {
		t.Fatalf("list_processes should show the sleeper: %v", res)
	}
	// read-only tasks cannot stop anything
	if res := call(t, a, "stop_process", map[string]any{"task_id": r, "pid": pid}); !strings.Contains(fmt.Sprint(res["_err"]), "write task") {
		t.Fatalf("read-only task must not stop programs: %v", res)
	}
	// protected, unknown and wrongly named programs are refused
	if res := call(t, a, "stop_process", map[string]any{"task_id": w, "pid": os.Getpid()}); !strings.Contains(fmt.Sprint(res["_err"]), "cannot be stopped") {
		t.Fatalf("Mirror's own process must be protected: %v", res)
	}
	if res := call(t, a, "stop_process", map[string]any{"task_id": w, "pid": 999999}); res["_err"] == nil {
		t.Fatalf("unknown pid must fail: %v", res)
	}
	if res := call(t, a, "stop_process", map[string]any{"task_id": w, "pid": pid, "name": "notepad"}); !strings.Contains(fmt.Sprint(res["_err"]), "not notepad") {
		t.Fatalf("wrong name must be refused: %v", res)
	}
	select {
	case <-done:
		t.Fatal("the sleeper was stopped by a refused call")
	default:
	}
	// a polite stop works and is audited
	res = call(t, a, "stop_process", map[string]any{"task_id": w, "pid": pid, "name": "sleep"})
	if res["_err"] != nil || res["stopped"] != "sleep" {
		t.Fatalf("stop_process: %v", res)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the program did not end")
	}
	tail := fmt.Sprint(a.audit.Tail(10))
	if !strings.Contains(tail, "proc.stop") {
		t.Fatalf("stop not audited: %s", tail)
	}
}

func TestForceStopAsksUnlessHandsOff(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	pid, done := sleeper(t)
	w := start(t, a, true, work)["task_id"].(string)
	res := call(t, a, "stop_process", map[string]any{"task_id": w, "pid": pid, "force": true})
	if res["state"] != "awaiting_approval" {
		t.Fatalf("a hard stop should ask the owner in balanced mode: %v", res)
	}
	select {
	case <-done:
		t.Fatal("stopped before the owner approved")
	default:
	}
	a.updateConfig(func(c *Config) { c.Mode = "handsoff" })
	res = call(t, a, "stop_process", map[string]any{"task_id": w, "pid": pid, "force": true})
	if res["_err"] != nil {
		t.Fatalf("hands-off mode should stop it: %v", res)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("force stop did not end the program")
	}
}

func TestWholePCSession(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	for _, tool := range []string{"start_task", "start_readonly_task"} {
		res := call(t, a, tool, map[string]any{"goal": "tidy everything", "paths": []any{"PC"}, "write": true, "minutes": 240})
		if res["state"] != "awaiting_approval" {
			t.Fatalf("%s: a whole-PC session always asks: %v", tool, res)
		}
		task, _ := a.store.Get(res["task_id"].(string))
		if !task.PC || len(task.Paths) == 0 || task.Paths[0] != pcRoots()[0] {
			t.Fatalf("%s: task should cover the drives: %+v", tool, task)
		}
		if task.Minutes > maxPCMinutes {
			t.Fatalf("whole-PC sessions are capped at %d minutes, got %d", maxPCMinutes, task.Minutes)
		}
		var detail string
		for _, ap := range a.store.Pending() {
			if ap.TaskID == task.ID {
				detail = ap.Detail
			}
		}
		if !strings.Contains(detail, "WHOLE-PC SESSION") || !strings.Contains(detail, "cannot be undone") {
			t.Fatalf("the approval must say plainly what it grants: %q", detail)
		}
		if tool == "start_readonly_task" && task.Write {
			t.Fatal("a read-only whole-PC session must not allow changes")
		}
	}
	// the other spellings of "the whole PC"
	for _, p := range []string{"pc", "Whole PC", "everything", "*", "All drives"} {
		if wholePCRoots([]string{p}) == nil {
			t.Errorf("%q should mean the whole PC", p)
		}
	}
	if wholePCRoots([]string{"C:\\Users\\HP", "C:\\"}) != nil || wholePCRoots([]string{"/tmp/pc-notes"}) != nil {
		t.Error("ordinary folders must not become a whole-PC session")
	}
}

func TestWholePCRespectsPrivateAndPause(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	a.store.SetPaused(true)
	res := call(t, a, "start_task", map[string]any{"goal": "x", "paths": []any{"PC"}, "write": true})
	if res["state"] != "denied" {
		t.Fatalf("paused means denied: %v", res)
	}
}

func TestWholePCNoSnapshotWalk(t *testing.T) {
	a, _, _, _ := newTestApp(t)
	pol := a.local.policy(a.polSnap())
	t0 := time.Now()
	note := a.local.ensureSnap(pol, &Task{ID: "t_pc", Write: true, Paths: pcRoots(), PC: true})
	if !strings.Contains(note, "whole-PC") || time.Since(t0) > time.Second {
		t.Fatalf("a whole drive must not be copied: %q (%v)", note, time.Since(t0))
	}
}

func TestStartProgramCommand(t *testing.T) {
	ok := map[string]string{
		"notepad":                   "Start-Process -FilePath 'notepad'",
		"C:\\Tools\\app.exe":        "Start-Process -FilePath 'C:\\Tools\\app.exe'",
		"it's.exe":                  "Start-Process -FilePath 'it''s.exe'",
		"https://example.com/a?b=1": "Start-Process -FilePath 'https://example.com/a?b=1'",
	}
	for in, want := range ok {
		got, err := startProgramCommand(in, "")
		if err != nil || got != want {
			t.Errorf("%q -> %q, %v; want %q", in, got, err, want)
		}
	}
	if got, _ := startProgramCommand("notepad", "a.txt 'x'"); got != "Start-Process -FilePath 'notepad' -ArgumentList 'a.txt ''x'''" {
		t.Errorf("args quoting: %q", got)
	}
	for _, bad := range []string{"", "calc;calc", "calc | more", "ms-msdt:/id PCWDiagnostic", "search-ms:query=x", "file:///c:/x", "$env:ComSpec", "a\nb", "x`y"} {
		if _, err := startProgramCommand(bad, ""); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	if _, err := startProgramCommand("notepad", "x\ny"); err == nil {
		t.Error("newlines in arguments must be refused")
	}
}

func TestStartProgramToolRules(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	r := start(t, a, false, work)["task_id"].(string)
	w := start(t, a, true, work)["task_id"].(string)
	if res := call(t, a, "start_program", map[string]any{"task_id": r, "program": "notepad"}); !strings.Contains(fmt.Sprint(res["_err"]), "write task") {
		t.Fatalf("read-only task must not open programs: %v", res)
	}
	if res := call(t, a, "start_program", map[string]any{"task_id": w, "program": "mirror.exe"}); !strings.Contains(fmt.Sprint(res["_err"]), "Mirror") {
		t.Fatalf("Mirror must not be opened or controlled from a task: %v", res)
	}
	if res := call(t, a, "start_program", map[string]any{"task_id": w, "program": "ms-msdt:/id x"}); res["_err"] == nil {
		t.Fatalf("protocol handlers must be refused: %v", res)
	}
	if res := call(t, a, "start_program", map[string]any{"task_id": w, "program": filepathOutside(work) + "/tool.exe"}); !strings.Contains(fmt.Sprint(res["_err"]), "outside this task") {
		t.Fatalf("a program outside the task's folders needs a task that includes it: %v", res)
	}
}

func filepathOutside(work string) string { return strings.TrimSuffix(work, "/work") + "/other" }

func TestLiveEndpoints(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	w := start(t, a, true, work)["task_id"].(string)
	jb := startShell(w, "echo "+a.cfg().Token+"; sleep 30", work, time.Minute)
	jb.command = "echo " + a.cfg().Token + "; sleep 30"
	a.local.jobs.put(jb)
	t.Cleanup(jb.cancel)

	code, m := adminDo(t, a, "GET", "/admin/live", "")
	jobs, _ := m["jobs"].([]any)
	if code != 200 || len(jobs) != 1 {
		t.Fatalf("live: %d %v", code, m)
	}
	j := jobs[0].(map[string]any)
	if j["running"] != true || j["goal"] != "test" || strings.Contains(fmt.Sprint(j["command"]), a.cfg().Token) {
		t.Fatalf("a running command should show its goal, and never the secret link: %v", j)
	}
	code, m = adminDo(t, a, "POST", "/admin/job/stop", fmt.Sprintf(`{"id":%q}`, jb.id))
	if code != 200 || m["stopped"] != true {
		t.Fatalf("stop command: %d %v", code, m)
	}
	select {
	case <-jb.done:
	case <-time.After(5 * time.Second):
		t.Fatal("command still running after the owner pressed Stop")
	}
	_, m = adminDo(t, a, "GET", "/admin/live", "")
	if m["jobs"].([]any)[0].(map[string]any)["running"] != false {
		t.Fatalf("stopped command should show as finished: %v", m)
	}

	pid, pdone := sleeper(t)
	code, m = adminDo(t, a, "GET", "/admin/procs?q=sleep", "")
	if code != 200 || m["total"] == nil {
		t.Fatalf("procs: %d %v", code, m)
	}
	// Mirror's own process can never be stopped from the dashboard either
	code, m = adminDo(t, a, "POST", "/admin/proc/stop", fmt.Sprintf(`{"pid":%d}`, os.Getpid()))
	if code != 400 || !strings.Contains(fmt.Sprint(m["error"]), "cannot be stopped") {
		t.Fatalf("own process: %d %v", code, m)
	}
	code, m = adminDo(t, a, "POST", "/admin/proc/stop", fmt.Sprintf(`{"pid":%d,"name":"sleep"}`, pid))
	if code != 200 || m["ok"] != true {
		t.Fatalf("owner stop: %d %v", code, m)
	}
	select {
	case <-pdone:
	case <-time.After(5 * time.Second):
		t.Fatal("program still running after the owner pressed Stop")
	}
	if !strings.Contains(fmt.Sprint(a.audit.Tail(10)), "owner") {
		t.Fatal("the owner's stop should be in the log")
	}
	// the Live endpoints need sign-in
	req := httptest.NewRequest("GET", "/admin/live", nil)
	req.Host = a.cfg().AdminAddr
	rec := httptest.NewRecorder()
	a.adminMux().ServeHTTP(rec, req)
	if rec.Code == 200 {
		t.Fatal("/admin/live must need the owner's sign-in")
	}
}

// A folder named "Mirror PC" must not trip the guard that keeps the AI away from Mirror itself.
func TestMirrorNamedFoldersAreNotBlocked(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	wt := &Task{ID: "t_x", Paths: []string{work}, Write: true}
	okCmds := []string{
		"Compress-Archive -Path '" + work + "/Mirror-PC/*.md' -DestinationPath '" + work + "/Mirror PC/docs.zip'",
		"Get-ChildItem '" + work + "/Mirror PC'",
		"cd '" + work + "/Mirror PC'; ls",
		"Get-Content " + work + "/Mirror-PC/README.md | Select-String mirror",
		"New-Item -ItemType Directory '" + work + "/Mirror PC'",
		"Stop-Process -Name notepad; Get-ChildItem '" + work + "/Mirror PC'",
	}
	for _, c := range okCmds {
		if v, why := a.pol.Classify(c, wt); v == "block" {
			t.Errorf("%q must not be blocked: %s", c, why)
		}
	}
	blocked := []string{
		`& "C:\Program Files\Mirror\mirror.exe" set-passcode`,
		"mirror set-passcode",
		"cd " + work + "; mirror status",
		"./mirrord.exe",
		"C:\\Tools\\mirror --help",
		"Stop-Process -Name mirrord",
		"Get-Process | Where Name -like 'mirror*' | Stop-Process; Stop-Process -Name mirror",
		"taskkill /F /IM mirror.exe",
		"schtasks /End /TN MirrorWorker",
		"Stop-ScheduledTask -TaskName MirrorGuardian",
		"Stop-Service Mirror",
	}
	for _, c := range blocked {
		if v, _ := a.pol.Classify(c, wt); v != "block" {
			t.Errorf("%q must be blocked, got %q", c, v)
		}
	}
}

func TestProtectedProcCheckIsFast(t *testing.T) {
	t0 := time.Now()
	for i := 0; i < 5000; i++ {
		protectedProc(ProcInfo{PID: 10000 + i, Name: "app.exe"})
	}
	if d := time.Since(t0); d > 300*time.Millisecond {
		t.Fatalf("checking 5000 programs took %v: look-ups of Mirror's own process must be cached", d)
	}
}

func TestOwnerStopEscalatesButAIDoesNot(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	pid, _ := sleeper(t)
	var calls []bool
	old := killFn
	killFn = func(p int, force bool) error {
		calls = append(calls, force)
		if !force {
			return errNeedForce // a background program with no window
		}
		return nil
	}
	t.Cleanup(func() { killFn = old })
	w := start(t, a, true, work)["task_id"].(string)
	a.updateConfig(func(c *Config) { c.Mode = "handsoff" })

	for _, args := range []map[string]any{
		{"task_id": w, "pid": pid},
		{"task_id": w, "pid": pid, "owner_force": true}, // the AI may not claim to be the owner
	} {
		res := call(t, a, "stop_process", args)
		if !strings.Contains(fmt.Sprint(res["_err"]), "no window to close") {
			t.Fatalf("the AI must be told to ask for force, got %v", res)
		}
	}
	if len(calls) != 2 || calls[0] || calls[1] {
		t.Fatalf("the AI must never escalate by itself: %v", calls)
	}
	calls = nil
	code, m := adminDo(t, a, "POST", "/admin/proc/stop", fmt.Sprintf(`{"pid":%d,"name":"sleep"}`, pid))
	if code != 200 || m["force"] != true || len(calls) != 2 || calls[0] || !calls[1] {
		t.Fatalf("the owner's Stop should close politely, then end it: %d %v %v", code, m, calls)
	}
}

// This runs the way the real PC does: a Guardian and a separate Worker talking over the private channel.
func TestHardenedLiveAndProcesses(t *testing.T) {
	a, work, stop := newHardened(t)
	defer stop()
	w := start(t, a, true, work)["task_id"].(string)

	done := make(chan map[string]any, 1)
	go func() {
		done <- call(t, a, "run_powershell", map[string]any{"task_id": w, "command": "sleep 100; echo finished"})
	}()
	var jobID string
	deadline := time.Now().Add(10 * time.Second)
	for jobID == "" && time.Now().Before(deadline) {
		code, m := adminDo(t, a, "GET", "/admin/live", "")
		if jobs, _ := m["jobs"].([]any); code == 200 && len(jobs) == 1 {
			j := jobs[0].(map[string]any)
			if j["running"] == true && strings.Contains(fmt.Sprint(j["command"]), "sleep 100") && j["goal"] == "test" {
				jobID = j["id"].(string)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if jobID == "" {
		t.Fatal("the Worker's running command never showed up on the Live endpoint")
	}
	code, m := adminDo(t, a, "POST", "/admin/job/stop", fmt.Sprintf(`{"id":%q}`, jobID))
	if code != 200 || m["stopped"] != true {
		t.Fatalf("stop command through the Worker: %d %v", code, m)
	}
	select {
	case res := <-done:
		if res["running"] == true || strings.Contains(fmt.Sprint(res["output"]), "finished") {
			t.Fatalf("the command should have been stopped: %v", res)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the AI's call never returned after the owner stopped the command")
	}

	pid, pdone := sleeper(t)
	code, m = adminDo(t, a, "GET", "/admin/procs?q=sleep", "")
	if code != 200 || m["error"] != nil || m["total"] == nil {
		t.Fatalf("procs through the Worker: %d %v", code, m)
	}
	found := false
	for _, x := range m["processes"].([]any) {
		if int(x.(map[string]any)["pid"].(float64)) == pid {
			found = true
		}
	}
	if !found {
		t.Fatalf("the sleeper is not in the list: %v", m)
	}
	res := call(t, a, "list_processes", map[string]any{"task_id": w, "name": "sleep"})
	if res["_err"] != nil || res["processes"] == nil {
		t.Fatalf("list_processes through the Worker: %v", res)
	}
	code, m = adminDo(t, a, "POST", "/admin/proc/stop", fmt.Sprintf(`{"pid":%d,"name":"sleep"}`, pid))
	if code != 200 || m["ok"] != true {
		t.Fatalf("owner stop through the Worker: %d %v", code, m)
	}
	select {
	case <-pdone:
	case <-time.After(5 * time.Second):
		t.Fatal("program still running")
	}
}

func TestHardenedWholePCSession(t *testing.T) {
	a, work, stop := newHardened(t)
	defer stop()
	answer := make(chan int, 1)
	var mu sync.Mutex
	var lastText string
	askedText := func() string { mu.Lock(); defer mu.Unlock(); return lastText }
	a.confirmFn = func(title, text string, d time.Duration) int {
		mu.Lock()
		lastText = text
		mu.Unlock()
		return <-answer
	}
	a.noti.hook = func(ap *Approval, reminder bool) {
		if !reminder {
			go a.askOnPC(ap)
		}
	}
	// the owner says No
	res := call(t, a, "start_task", map[string]any{"goal": "look around", "paths": []any{"PC"}, "write": true})
	if res["state"] != "awaiting_approval" {
		t.Fatalf("%v", res)
	}
	answer <- 7
	time.Sleep(300 * time.Millisecond)
	if st := call(t, a, "task_status", map[string]any{"task_id": res["task_id"]}); st["state"] != "denied" {
		t.Fatalf("No means denied: %v", st)
	}
	// the owner says Yes
	res = call(t, a, "start_task", map[string]any{"goal": "tidy up", "paths": []any{"PC"}, "write": true, "minutes": 500})
	id := res["task_id"].(string)
	answer <- 6
	st := call(t, a, "task_status", map[string]any{"task_id": id, "wait_seconds": 10})
	if st["state"] != "active" {
		t.Fatalf("Yes should open the session: %v", st)
	}
	if txt := askedText(); !strings.Contains(txt, "WHOLE-PC SESSION") || !strings.Contains(txt, "cannot be undone") {
		t.Fatalf("the box on the PC must say what it grants: %q", txt)
	}
	task, _ := a.store.Get(id)
	if !task.PC || task.Minutes != maxPCMinutes {
		t.Fatalf("PC flag/limit lost on the way: %+v", task)
	}
	// it really reaches outside the work folder...
	if r := call(t, a, "list_dir", map[string]any{"task_id": id, "path": "/"}); r["_err"] != nil {
		t.Fatalf("a whole-PC session should list the drive: %v", r)
	}
	if r := call(t, a, "run_powershell", map[string]any{"task_id": id, "command": "echo hello-pc"}); !strings.Contains(fmt.Sprint(r["output"]), "hello-pc") {
		t.Fatalf("commands should run: %v", r)
	}
	// ...but Private folders stay private, and Mirror's own data most of all
	dataFile := a.dir + "/state.json"
	if r := call(t, a, "read_file", map[string]any{"task_id": id, "path": dataFile}); r["_err"] == nil {
		t.Fatalf("Mirror's own data must stay private inside a whole-PC session: %v", r)
	}
	if r := call(t, a, "run_powershell", map[string]any{"task_id": id, "command": "cat " + dataFile}); r["_err"] == nil {
		t.Fatalf("commands must not read Mirror's data either: %v", r)
	}
	// the session shows on the dashboard as a whole-PC session and the owner can end it
	code, m := adminDo(t, a, "GET", "/admin/state", "")
	pcSeen := false
	for _, x := range m["tasks"].([]any) {
		if tt := x.(map[string]any); tt["id"] == id && tt["pc"] == true {
			pcSeen = true
		}
	}
	if code != 200 || !pcSeen {
		t.Fatalf("the dashboard must see the whole-PC flag: %d %v", code, m["tasks"])
	}
	if code, _ = adminDo(t, a, "POST", "/admin/task", fmt.Sprintf(`{"id":%q,"action":"end"}`, id)); code != 200 {
		t.Fatal("owner could not end the session")
	}
	if r := call(t, a, "list_dir", map[string]any{"task_id": id, "path": work}); r["_err"] == nil {
		t.Fatalf("ended session must stop working: %v", r)
	}
	_ = work
}
