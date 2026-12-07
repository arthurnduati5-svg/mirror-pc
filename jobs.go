package main

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Long commands never block a web request: run waits up to runWait, then hands back a job id
// that run_result keeps polling. This is what removes the ~100 second web timeouts.
const runWait = 40 * time.Second

type job struct {
	id, task string
	command  string
	buf      *capBuf
	done     chan struct{}
	exit     int
	timedOut bool
	err      error
	started  time.Time
	cancel   context.CancelFunc
}

type jobTable struct {
	mu   sync.Mutex
	jobs map[string]*job
}

func (jt *jobTable) put(j *job) {
	jt.mu.Lock()
	defer jt.mu.Unlock()
	if jt.jobs == nil {
		jt.jobs = map[string]*job{}
	}
	for id, o := range jt.jobs { // forget old finished jobs
		select {
		case <-o.done:
			if time.Since(o.started) > 2*time.Hour {
				delete(jt.jobs, id)
			}
		default:
		}
	}
	jt.jobs[j.id] = j
}

func (jt *jobTable) get(id string) *job {
	jt.mu.Lock()
	defer jt.mu.Unlock()
	return jt.jobs[id]
}

func (jt *jobTable) kill(task string, all bool) int {
	jt.mu.Lock()
	defer jt.mu.Unlock()
	n := 0
	for _, j := range jt.jobs {
		if all || j.task == task {
			select {
			case <-j.done:
			default:
				j.cancel()
				n++
			}
		}
	}
	return n
}

// list describes running commands, plus ones that ended in the last ten minutes, newest first.
func (jt *jobTable) list() []map[string]any {
	jt.mu.Lock()
	defer jt.mu.Unlock()
	var all []*job
	for _, j := range jt.jobs {
		all = append(all, j)
	}
	sort.Slice(all, func(i, k int) bool { return all[i].started.After(all[k].started) })
	var out []map[string]any
	for _, j := range all {
		running := true
		select {
		case <-j.done:
			running = false
		default:
		}
		if !running && time.Since(j.started) > 10*time.Minute {
			continue
		}
		out = append(out, map[string]any{"id": j.id, "task": j.task, "command": truncate(j.command, 240), "running": running,
			"started": j.started.Format(time.RFC3339), "seconds": int(time.Since(j.started).Seconds())})
		if len(out) >= 30 {
			break
		}
	}
	return out
}

// killOne stops one command by id.
func (jt *jobTable) killOne(id string) bool {
	jt.mu.Lock()
	defer jt.mu.Unlock()
	j := jt.jobs[id]
	if j == nil {
		return false
	}
	select {
	case <-j.done:
		return false
	default:
		j.cancel()
		return true
	}
}

func startShell(task, command, cwd string, timeout time.Duration) *job {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	j := &job{id: "j_" + newToken(5), task: task, buf: &capBuf{}, done: make(chan struct{}), started: time.Now(), cancel: cancel}
	name, args := shellArgs(command)
	cmd := quietCommandContext(ctx, name, args...)
	cmd.Dir = cwd
	cmd.Cancel = func() error { killTree(cmd); return nil }
	cmd.WaitDelay = 3 * time.Second
	cmd.Stdout, cmd.Stderr = j.buf, j.buf
	go func() {
		defer close(j.done)
		defer cancel()
		err := cmd.Run()
		j.timedOut = ctx.Err() == context.DeadlineExceeded
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				j.exit = ee.ExitCode()
			} else if j.timedOut {
				j.exit = -1
			} else {
				j.err = err
			}
		}
	}()
	return j
}

// await waits for the job up to d and describes where it stands.
func (l *Local) awaitJob(pol *Policy, t *Task, j *job, d time.Duration) map[string]any {
	select {
	case <-j.done:
	case <-time.After(d):
	}
	res := map[string]any{"job_id": j.id, "output": j.buf.String(), "duration_ms": time.Since(j.started).Milliseconds()}
	select {
	case <-j.done:
		if j.err != nil {
			res["error"] = j.err.Error()
		}
		res["exit_code"], res["running"] = j.exit, false
		if j.timedOut {
			res["timed_out"] = true
			res["note"] = "stopped: it ran past its time limit"
		}
		if t != nil && t.Write {
			if ch := l.bk.Changes(t.ID, pol.Secret); len(ch) > 0 {
				sort.Strings(ch)
				if len(ch) > 25 {
					ch = append(ch[:25], fmt.Sprintf("… and %d more", len(ch)-25))
				}
				res["files_changed_in_task"] = ch
			}
		}
	default:
		res["running"] = true
		res["note"] = "Still running in the background (nothing is lost). Call run_result with this job_id to keep waiting for it, or with kill=true to stop it. Tell the user it is still working."
	}
	return res
}

func (l *Local) runResult(pol *Policy, t *Task, args map[string]any) (map[string]any, error) {
	j := l.jobs.get(argStr(args, "job_id"))
	if j == nil || j.task != t.ID {
		return nil, fmt.Errorf("no such job in this task")
	}
	if argBool(args, "kill", false) {
		j.cancel()
	}
	w := time.Duration(clampMinutes(argInt(args, "wait_seconds", 40), 40, 40)) * time.Second
	return l.awaitJob(pol, t, j, w), nil
}

func redactOut(res map[string]any, secrets ...string) {
	if out, ok := res["output"].(string); ok {
		for _, s := range secrets {
			if s != "" {
				out = strings.ReplaceAll(out, s, "[redacted]")
			}
		}
		res["output"] = out
	}
}
