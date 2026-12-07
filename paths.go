package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var (
	reEnvPct = regexp.MustCompile(`%([A-Za-z0-9_()]+)%`)
	reEnvPS  = regexp.MustCompile(`(?i)\$env:([A-Za-z0-9_]+)`)
)

func expandEnv(s string) string {
	s = reEnvPct.ReplaceAllStringFunc(s, func(m string) string {
		if v := os.Getenv(strings.Trim(m, "%")); v != "" {
			return v
		}
		return m
	})
	s = reEnvPS.ReplaceAllStringFunc(s, func(m string) string {
		name := reEnvPS.FindStringSubmatch(m)[1]
		if v := os.Getenv(name); v != "" {
			return v
		}
		return m
	})
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			s = h + s[1:]
		}
	}
	return s
}

// normPath returns an absolute, symlink-resolved, case-folded (on Windows) path.
func normPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	p = expandEnv(p)
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = resolveExisting(filepath.Clean(abs))
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
	}
	return abs
}

// resolveExisting resolves symlinks on the longest existing ancestor.
func resolveExisting(p string) string {
	cur, rest := p, ""
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			if rest == "" {
				return r
			}
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		if rest == "" {
			rest = filepath.Base(cur)
		} else {
			rest = filepath.Join(filepath.Base(cur), rest)
		}
		cur = parent
	}
}

// within reports whether path is root or beneath it. Both must be normalized.
func within(path, root string) bool {
	if path == root {
		return true
	}
	r := root
	if !strings.HasSuffix(r, string(filepath.Separator)) {
		r += string(filepath.Separator)
	}
	return strings.HasPrefix(path, r)
}

func isRoot(p string) bool {
	return filepath.Dir(p) == p
}
