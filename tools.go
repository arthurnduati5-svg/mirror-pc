package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Tool struct {
	Name        string
	Desc        string
	Props       map[string]any
	Required    []string
	ReadOnly    bool
	Destructive bool
	Fn          func(a *App, args map[string]any, client string) (any, error)
}

func sp(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func ip(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
func bp(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
func ap(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func argStr(m map[string]any, k string) string {
	if v, ok := m[k]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprint(v)
	}
	return ""
}
func argInt(m map[string]any, k string, def int) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

// argPos is argInt for sizes and limits: zero or negative (which some AI apps send for "not set") means the default.
func argPos(m map[string]any, k string, def int) int {
	if n := argInt(m, k, def); n > 0 {
		return n
	}
	return def
}

func argBool(m map[string]any, k string, def bool) bool {
	switch v := m[k].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true")
	}
	return def
}
func argStrs(m map[string]any, k string) []string {
	var out []string
	switch v := m[k].(type) {
	case []any:
		for _, x := range v {
			if s := strings.TrimSpace(fmt.Sprint(x)); s != "" {
				out = append(out, s)
			}
		}
	case string:
		for _, s := range strings.FieldsFunc(v, func(r rune) bool { return r == '\n' || r == ';' }) {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

var taskID = sp("The task_id returned by start_task")

func toolList() []Tool {
	return []Tool{
		{
			Name: "start_task",
			Desc: "FIRST CALL. Open a task: goal, folders (paths), write=true only if you must change things. Read-only and work-folder tasks start instantly; others make the owner's PC ding and may take minutes (awaiting_approval): then poll task_status(wait_seconds=30). To work across the whole PC (all drives, programs, system tasks) pass paths=[\"PC\"]: the owner approves one session of up to 2 hours.",
			Props: map[string]any{"goal": sp("One sentence the owner reads when approving"), "paths": ap("Absolute folders or files you need, e.g. C:\\Projects\\App"),
				"write": bp("true only if you must create, edit, delete or run commands that change things"), "minutes": ip("How long you need (default 60, max 240)")},
			Required: []string{"goal", "paths"},
			Fn:       func(a *App, args map[string]any, c string) (any, error) { return toolStartTask(a, args, c, false) },
		},
		{
			Name: "start_readonly_task",
			Desc: "Open a READ-ONLY task: look at files and run read-only commands. Starts instantly and cannot change anything on the PC. Use start_task only when you must change things.",
			Props: map[string]any{"goal": sp("One sentence about what you are looking for"), "paths": ap("Absolute folders or files to look at"),
				"minutes": ip("How long you need (default 60, max 240)")},
			Required: []string{"goal", "paths"}, ReadOnly: true,
			Fn: func(a *App, args map[string]any, c string) (any, error) { return toolStartTask(a, args, c, true) },
		},
		{
			Name: "task_status", Desc: "Check a task. wait_seconds (max 45) waits until the owner decides: use it instead of asking the user to approve anything.",
			Props: map[string]any{"task_id": taskID, "wait_seconds": ip("Seconds to wait for a change (0-45)")}, Required: []string{"task_id"}, ReadOnly: true, Fn: toolTaskStatus,
		},
		{
			Name: "end_task", Desc: "Finish a task and get a summary of what changed.",
			Props: map[string]any{"task_id": taskID}, Required: []string{"task_id"}, Fn: toolEndTask,
		},
		{
			Name: "undo_task", Desc: "Restore every file this task changed or deleted to how it was before the task started.",
			Props: map[string]any{"task_id": taskID}, Required: []string{"task_id"}, Destructive: true, Fn: toolUndo,
		},
		{
			Name: "list_dir", Desc: "List a folder inside the task's scope.",
			Props:    map[string]any{"task_id": taskID, "path": sp("Folder (default: first task folder)"), "recursive": bp("Include subfolders (max depth 3)"), "max_entries": ip("Default 300")},
			Required: []string{"task_id"}, ReadOnly: true, Fn: fileTool("list_dir"),
		},
		{
			Name: "read_file", Desc: "Read a text file. The file is returned in the \"text\" field (60 KB per call by default, 200 KB max; use offset to continue).",
			Props:    map[string]any{"task_id": taskID, "path": sp("File path"), "offset": ip("Byte offset"), "max_bytes": ip("Default 60000")},
			Required: []string{"task_id", "path"}, ReadOnly: true, Fn: fileTool("read_file"),
		},
		{
			Name: "search_files", Desc: "Find files by name pattern and/or text inside them (skips node_modules, .git and secret files).",
			Props:    map[string]any{"task_id": taskID, "path": sp("Folder to search (default: first task folder)"), "name": sp("Glob such as *.py"), "contains": sp("Case-insensitive text to find"), "max_results": ip("Default 100")},
			Required: []string{"task_id"}, ReadOnly: true, Fn: fileTool("search_files"),
		},
		{
			Name: "write_file", Desc: "Create or overwrite a text file. The previous version is backed up automatically.",
			Props:    map[string]any{"task_id": taskID, "path": sp("File path"), "content": sp("Full file content"), "create_dirs": bp("Create missing folders (default true)")},
			Required: []string{"task_id", "path", "content"}, Destructive: true, Fn: fileTool("write_file"),
		},
		{
			Name: "edit_file", Desc: "Replace exact text in a file. Fails if the text is missing or matches several places (unless replace_all).",
			Props:    map[string]any{"task_id": taskID, "path": sp("File path"), "old": sp("Exact text to replace"), "new": sp("Replacement text"), "replace_all": bp("Replace every match")},
			Required: []string{"task_id", "path", "old", "new"}, Destructive: true, Fn: fileTool("edit_file"),
		},
		{
			Name: "make_dir", Desc: "Create a folder (and parents).",
			Props: map[string]any{"task_id": taskID, "path": sp("Folder path")}, Required: []string{"task_id", "path"}, Fn: fileTool("make_dir"),
		},
		{
			Name: "delete_path", Desc: "Delete a file or folder. It is backed up first, so undo_task can bring it back.",
			Props: map[string]any{"task_id": taskID, "path": sp("File or folder")}, Required: []string{"task_id", "path"}, Destructive: true, Fn: fileTool("delete_path"),
		},
		{
			Name: "run_powershell", Desc: "Run PowerShell on the owner's real Windows PC (normal user, not admin). Dangerous commands wait for the owner's OK (awaiting_approval): poll task_status, then repeat the identical command. If it returns running=true, the command is still working in the background: call run_result with the job_id (never re-run it).",
			Props:    map[string]any{"task_id": taskID, "command": sp("PowerShell command or script text"), "cwd": sp("Working folder (default: first task folder)"), "timeout_seconds": ip("Total allowed run time, default 600")},
			Required: []string{"task_id", "command"}, Destructive: true,
			Fn: func(a *App, args map[string]any, _ string) (any, error) { return runCommand(a, args, false) },
		},
		{
			Name: "run_readonly_command", Desc: "Run only clearly read-only PowerShell commands. Examples: Get-ChildItem/dir, Get-Content, Select-String, git status, git diff, and read-only inspection commands. For scoped files, prefer list_dir, read_file or search_files; they avoid PowerShell command-policy refusals. Do not use scripts, aliases, redirects, pipelines with possible writes, or commands whose side effects are unclear. If refused, do not retry a reworded command: use the scoped file tools, or start a write task and use run_powershell only when a change is genuinely required (owner approval may be needed).",
			Props:    map[string]any{"task_id": taskID, "command": sp("Read-only PowerShell command"), "cwd": sp("Working folder (default: first task folder)"), "timeout_seconds": ip("Total allowed run time, default 600")},
			Required: []string{"task_id", "command"}, ReadOnly: true,
			Fn: func(a *App, args map[string]any, _ string) (any, error) { return runCommand(a, args, true) },
		},
		{
			Name: "run_result", Desc: "Check on a command that is still running (run_powershell returned running=true with a job_id). Waits up to 40 s; kill=true stops it.",
			Props:    map[string]any{"task_id": taskID, "job_id": sp("job_id from run_powershell"), "kill": bp("Stop the command"), "wait_seconds": ip("Up to 40")},
			Required: []string{"task_id", "job_id"}, ReadOnly: true,
			Fn: func(a *App, args map[string]any, _ string) (any, error) {
				t, err := a.active(args)
				if err != nil {
					return nil, err
				}
				res, err := a.ex.Exec("run_result", t, args, a.polSnap())
				if err != nil {
					return nil, err
				}
				a.redactAll(res)
				return res, nil
			},
		},
		{
			Name: "list_processes", Desc: "List programs running on the PC (biggest memory users first). Use name to filter. Each has a pid; protected ones (Windows core, Mirror) cannot be stopped.",
			Props:    map[string]any{"task_id": taskID, "name": sp("Only programs whose name contains this"), "top": ip("How many to show (default 60, max 300)")},
			Required: []string{"task_id"}, ReadOnly: true,
			Fn: func(a *App, args map[string]any, _ string) (any, error) {
				t, err := a.active(args)
				if err != nil {
					return nil, err
				}
				return a.ex.Exec("procs", t, args, a.polSnap())
			},
		},
		{
			Name: "stop_process", Desc: "Stop a running program by pid (from list_processes). Needs a write task. Closes it politely first; force=true ends it at once and may ask the owner. Windows core and Mirror are protected.",
			Props:    map[string]any{"task_id": taskID, "pid": ip("Program number from list_processes"), "name": sp("Its name, to be sure it is the right one"), "force": bp("End it immediately, unsaved work is lost")},
			Required: []string{"task_id", "pid"}, Destructive: true, Fn: toolStopProcess,
		},
		{
			Name: "start_program", Desc: "Open a program, file or web page on the PC's screen, as the owner would. program is an exe name or path, a file, or an http(s) link. Needs a write task.",
			Props:    map[string]any{"task_id": taskID, "program": sp("e.g. notepad, C:\\Tools\\app.exe, https://example.com"), "args": sp("Arguments (optional)")},
			Required: []string{"task_id", "program"}, Destructive: true, Fn: toolStartProgram,
		},
		{
			Name: "system_info", Desc: "OS, user, host, time and the task's scope.",
			Props: map[string]any{"task_id": taskID}, Required: []string{"task_id"}, ReadOnly: true, Fn: fileTool("system_info"),
		},
	}
}

func findTool(name string) *Tool {
	for _, t := range toolList() {
		if t.Name == name {
			tt := t
			return &tt
		}
	}
	return nil
}

// CallTool runs a tool and writes it to the audit log.
func (a *App) CallTool(name string, args map[string]any, client string) (res any, err error) {
	t := findTool(name)
	if t == nil {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	if args == nil {
		args = map[string]any{}
	}
	began := time.Now()
	defer func() {
		d := map[string]any{"tool": name, "task": argStr(args, "task_id"), "ok": err == nil, "client": client, "ms": time.Since(began).Milliseconds()}
		for _, k := range []string{"path", "command", "goal", "old", "program"} {
			if v := argStr(args, k); v != "" {
				d[k] = truncate(v, 300)
			}
		}
		if c := argStr(args, "content"); c != "" {
			d["content_bytes"] = len(c)
		}
		if err != nil {
			d["error"] = truncate(err.Error(), 300)
		}
		a.audit.Log("tool", d)
	}()
	return t.Fn(a, args, client)
}

func (a *App) active(args map[string]any) (*Task, error) {
	id := argStr(args, "task_id")
	if id == "" {
		return nil, fmt.Errorf("task_id is required. Call start_task first (read-only tasks in Work folders start instantly; elsewhere the owner approves first)")
	}
	return a.store.Active(id)
}

// fileTool wraps a file operation: the Guardian checks the task, the executor does the work.
func fileTool(op string) func(a *App, args map[string]any, client string) (any, error) {
	return func(a *App, args map[string]any, _ string) (any, error) {
		t, err := a.active(args)
		if err != nil {
			return nil, err
		}
		res, err := a.ex.Exec(op, t, args, a.polSnap())
		if err != nil {
			return nil, err
		}
		return res, nil
	}
}

func toolStartTask(a *App, args map[string]any, client string, readonly bool) (any, error) {
	goal := strings.TrimSpace(argStr(args, "goal"))
	if goal == "" {
		return nil, fmt.Errorf("goal is required: one sentence about what you are doing (the owner reads it)")
	}
	var paths []string
	pc := false
	if roots := wholePCRoots(argStrs(args, "paths")); roots != nil {
		paths, pc = roots, true
	} else {
		for _, p := range argStrs(args, "paths") {
			paths = append(paths, absPath(p))
		}
	}
	write := argBool(args, "write", false) && !readonly
	t, ap := a.store.newTask(goal, paths, write, argInt(args, "minutes", 0), client, pc)
	switch t.State {
	case "active":
		return map[string]any{"task_id": t.ID, "state": "active", "write": t.Write, "paths": t.Paths,
			"expires_at": t.Expires.Format(time.RFC3339),
			"tip":        "Use list_dir/read_file/search_files to look around, write_file/edit_file to change files, run_powershell to run things. Call end_task when done."}, nil
	case "pending":
		return map[string]any{"task_id": t.ID, "state": "awaiting_approval", "approval_id": ap.ID, "why_asked": t.Reason,
			"message": "The owner's PC just played a sound and showed a question (and their phone buzzed if set up). They may need a few minutes. Tell the user in one line, then call task_status with wait_seconds=30 until state is active. Do not ask the user to approve anything in this chat."}, nil
	default:
		return map[string]any{"task_id": t.ID, "state": "denied", "reason": t.Reason,
			"message": "Not possible as asked. Explain to the user and, if sensible, propose a smaller scope (for example read-only, or a folder inside their work zone)."}, nil
	}
}

func toolTaskStatus(a *App, args map[string]any, _ string) (any, error) {
	id := argStr(args, "task_id")
	wait := argInt(args, "wait_seconds", 0)
	if wait > 45 {
		wait = 45
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		t, ok := a.store.Get(id)
		if !ok {
			return nil, fmt.Errorf("unknown task id %q", id)
		}
		pend := a.store.PendingFor(id)
		waiting := t.State == "pending" || len(pend) > 0
		if !waiting || !time.Now().Before(deadline) {
			out := map[string]any{"task_id": t.ID, "state": t.State, "goal": t.Goal, "paths": t.Paths, "write": t.Write,
				"ops_used": t.Ops, "pending_approvals": pend}
			if t.State == "active" {
				out["expires_in_seconds"] = int(time.Until(t.Expires).Seconds())
			}
			if t.Reason != "" {
				out["reason"] = t.Reason
			}
			if waiting {
				out["message"] = "Still waiting for the owner. Poll again with wait_seconds=30; they were notified (and get a reminder after 5 minutes)."
			}
			return out, nil
		}
		a.store.Wait(time.Until(deadline))
	}
}

func toolEndTask(a *App, args map[string]any, _ string) (any, error) {
	id := argStr(args, "task_id")
	t, ok := a.store.Get(id)
	if !ok {
		return nil, fmt.Errorf("unknown task id %q", id)
	}
	a.store.End(id, "finished by the AI")
	out := map[string]any{"task_id": id, "state": "ended"}
	if t.Write {
		if info, err := a.ex.Exec("end_info", t, nil, a.polSnap()); err == nil {
			for k, v := range info {
				out[k] = v
			}
		}
	}
	return out, nil
}

func toolUndo(a *App, args map[string]any, _ string) (any, error) {
	id := argStr(args, "task_id")
	t, ok := a.store.Get(id)
	if !ok {
		return nil, fmt.Errorf("unknown task id %q", id)
	}
	if t.State == "pending" || t.State == "denied" {
		return nil, fmt.Errorf("nothing to undo: this task never started")
	}
	res, err := a.ex.Exec("undo", t, nil, a.polSnap())
	if err != nil {
		return nil, err
	}
	if t.SnapNote != "" {
		res["note"] = t.SnapNote
	}
	return res, nil
}

// runCommand handles run_powershell and run_readonly_command.
func runCommand(a *App, args map[string]any, readonlyOnly bool) (any, error) {
	t, err := a.active(args)
	if err != nil {
		return nil, err
	}
	cmd := strings.TrimSpace(argStr(args, "command"))
	if cmd == "" {
		return nil, fmt.Errorf("command is required")
	}
	if readonlyOnly {
		tt := *t
		tt.Write = false // judge it as a read-only task, whatever the task allows
		t = &tt
	}
	if pending, err := a.commandGate(t, cmd, readonlyOnly); err != nil || pending != nil {
		return pending, err
	}
	res, err := a.ex.Exec("run", t, args, a.polSnap())
	if err != nil {
		return nil, err
	}
	a.redactAll(res)
	if snap, _ := res["snapshotted"].(bool); snap && !t.Snapshot {
		note, _ := res["snap_note"].(string)
		a.store.MarkSnapshot(t.ID, note)
	}
	delete(res, "snapshotted")
	delete(res, "snap_note")
	return res, nil
}

// commandGate applies the command rules to a command line: it returns an error when the command is refused,
// a "waiting for the owner" reply when approval is needed, and (nil, nil) when it may go ahead.
func (a *App) commandGate(t *Task, cmd string, readonlyOnly bool) (map[string]any, error) {
	verdict, reason := a.pol.Classify(cmd, t)
	switch verdict {
	case "block":
		return nil, fmt.Errorf("%s", refusal(reason))
	case "scope", "need-write":
		if readonlyOnly && verdict == "need-write" {
			return nil, fmt.Errorf("run_readonly_command only runs commands that cannot change anything, and this one can. Instead: start a write task (start_task with write=true) and use run_powershell. The owner may be asked to approve it.")
		}
		return nil, fmt.Errorf("%s", reason)
	case "ask":
		if readonlyOnly {
			return nil, fmt.Errorf("run_readonly_command only runs read-only commands (%s). Use run_powershell", reason)
		}
		if !a.store.ConsumeCommand(t.ID, cmd) {
			switch a.store.CommandState(t.ID, cmd) {
			case "pending":
				return map[string]any{"state": "awaiting_approval", "message": "Waiting for the owner to approve this (they were notified). Call task_status with wait_seconds=30, then call this tool again with the identical arguments."}, nil
			case "denied":
				return nil, fmt.Errorf("the owner declined this. Tell the user and choose a different approach")
			case "expired":
				return nil, fmt.Errorf("the approval for this expired. Call again to request it anew")
			}
			ap := a.store.RequestCommand(t, cmd, reason)
			return map[string]any{"state": "awaiting_approval", "approval_id": ap.ID, "why_asked": reason,
				"message": "The owner was notified with a sound. Tell the user in one line, call task_status with wait_seconds=30, then call this tool again with the identical arguments once approved."}, nil
		}
	}
	return nil, nil
}

func toolStopProcess(a *App, args map[string]any, _ string) (any, error) {
	t, err := a.active(args)
	if err != nil {
		return nil, err
	}
	if !t.Write {
		return nil, fmt.Errorf("stopping a program needs a write task. Start a task with write=true")
	}
	pid := argInt(args, "pid", 0)
	if pid <= 0 {
		return nil, fmt.Errorf("pid is required (see list_processes)")
	}
	force := argBool(args, "force", false)
	if force {
		// A hard stop loses unsaved work: it follows the same approval rule as other force-kills.
		if pending, err := a.commandGate(t, fmt.Sprintf("Stop-Process -Id %d -Force", pid), false); err != nil || pending != nil {
			return pending, err
		}
	}
	clean := map[string]any{}
	for k, v := range args {
		if k != "owner_force" { // only the dashboard's Stop button may escalate on its own
			clean[k] = v
		}
	}
	res, err := a.ex.Exec("kill_proc", t, clean, a.polSnap())
	if err == nil {
		a.audit.Log("proc.stop", map[string]any{"by": "ai", "task": t.ID, "pid": pid, "name": res["stopped"], "force": force})
	}
	return res, err
}

var reProgramURL = regexp.MustCompile(`(?i)^https?://[^\s'"<>|;&]+$`)

// startProgramCommand builds the PowerShell that opens a program, or "" with a reason when it must not.
func startProgramCommand(program, argline string) (string, error) {
	program = strings.TrimSpace(program)
	if program == "" {
		return "", fmt.Errorf("program is required")
	}
	if strings.ContainsAny(program, "\n\r;|&`$<>") || strings.ContainsAny(argline, "\n\r") {
		return "", fmt.Errorf("program must be a plain name, path or link")
	}
	if i := strings.Index(program, ":"); i > 1 { // a link or protocol such as ms-msdt: only plain web links are allowed
		if !reProgramURL.MatchString(program) {
			return "", fmt.Errorf("only http and https links can be opened this way")
		}
	}
	q := func(x string) string { return "'" + strings.ReplaceAll(x, "'", "''") + "'" }
	cmd := "Start-Process -FilePath " + q(program)
	if a := strings.TrimSpace(argline); a != "" {
		cmd += " -ArgumentList " + q(a)
	}
	return cmd, nil
}

func toolStartProgram(a *App, args map[string]any, _ string) (any, error) {
	t, err := a.active(args)
	if err != nil {
		return nil, err
	}
	if !t.Write {
		return nil, fmt.Errorf("opening a program needs a write task. Start a task with write=true")
	}
	cmd, err := startProgramCommand(argStr(args, "program"), argStr(args, "args"))
	if err != nil {
		return nil, err
	}
	if pending, err := a.commandGate(t, cmd, false); err != nil || pending != nil {
		return pending, err
	}
	res, err := a.ex.Exec("run", t, map[string]any{"task_id": t.ID, "command": cmd, "timeout_seconds": 30}, a.polSnap())
	if err != nil {
		return nil, err
	}
	a.redactAll(res)
	delete(res, "snapshotted")
	delete(res, "snap_note")
	res["opened"] = argStr(args, "program")
	return res, nil
}

// wholePCRoots returns every drive when the AI asked for the whole PC (paths=["PC"]), otherwise nil.
func wholePCRoots(paths []string) []string {
	for _, p := range paths {
		switch strings.ToLower(strings.Trim(strings.TrimSpace(p), `\/.`)) {
		case "pc", "whole pc", "the pc", "this pc", "entire pc", "full pc", "all drives", "everything", "*":
			return pcRoots()
		}
	}
	return nil
}

func pcRoots() []string { return localDrives() }
