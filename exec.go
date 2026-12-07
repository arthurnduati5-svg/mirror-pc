package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	outHead = 48 << 10
	outTail = 16 << 10
)

type capBuf struct {
	mu    sync.Mutex
	head  []byte
	tail  []byte
	total int
}

func (c *capBuf) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total += len(p)
	rest := p
	if len(c.head) < outHead {
		n := outHead - len(c.head)
		if n > len(rest) {
			n = len(rest)
		}
		c.head = append(c.head, rest[:n]...)
		rest = rest[n:]
	}
	if len(rest) > 0 {
		c.tail = append(c.tail, rest...)
		if len(c.tail) > outTail {
			c.tail = c.tail[len(c.tail)-outTail:]
		}
	}
	return len(p), nil
}

func (c *capBuf) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.tail) == 0 {
		return string(c.head)
	}
	omitted := c.total - len(c.head) - len(c.tail)
	return string(c.head) + fmt.Sprintf("\n…[%d bytes of output omitted]…\n", omitted) + string(c.tail)
}

func shellArgs(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "powershell.exe", []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8; " + command}
	}
	return "sh", []string{"-c", command}
}

// runShell runs a command with a hard timeout, hidden window, and capped output.
func runShell(command, cwd string, timeout time.Duration, redact []string) (string, int, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	name, args := shellArgs(command)
	cmd := quietCommandContext(ctx, name, args...)
	cmd.Dir = cwd
	cmd.Cancel = func() error { killTree(cmd); return nil }
	cmd.WaitDelay = 3 * time.Second
	buf := &capBuf{}
	cmd.Stdout, cmd.Stderr = buf, buf
	err := cmd.Run()
	out := buf.String()
	for _, r := range redact {
		if r != "" {
			out = strings.ReplaceAll(out, r, "[redacted]")
		}
	}
	timedOut := ctx.Err() == context.DeadlineExceeded
	exit := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exit, err = ee.ExitCode(), nil
		} else if timedOut {
			exit, err = -1, nil
		}
	}
	return out, exit, timedOut, err
}
