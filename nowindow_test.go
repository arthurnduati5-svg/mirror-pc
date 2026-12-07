package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Mechanism, not advice: starting a program any way other than quietCommand/quietCommandContext opens a flashing
// console window on Windows (mirrord.exe has no console of its own). This test fails the build if that happens.
func TestNoDirectExec(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	re := regexp.MustCompile(`\bexec\.(Command|CommandContext)\(|os\.StartProcess\(|syscall\.StartProcess\(|ShellExecute`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "hidden.go" {
			continue
		}
		b, _ := os.ReadFile(f)
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if re.MatchString(line) {
				t.Errorf("%s:%d starts a program without hiding its window; use quietCommand/quietCommandContext: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
