package main

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// browse lists one folder for the dashboard's folder picker (no task needed; the owner is looking).
func (l *Local) browse(pol *Policy, args map[string]any) (map[string]any, error) {
	path := strings.TrimSpace(argStr(args, "path"))
	var entries []map[string]any
	add := func(p, name string, dir bool, size int64) {
		lvl := pol.Level(p)
		_, exp := pol.ExplicitLevel(p)
		secret := pol.Secret(p)
		if secret {
			lvl = LvlSecret
		}
		e := map[string]any{"name": name, "path": p, "dir": dir, "level": lvl, "explicit": exp}
		if !dir {
			e["size"] = size
		}
		entries = append(entries, e)
	}
	if path == "" {
		if runtime.GOOS == "windows" {
			for c := 'A'; c <= 'Z'; c++ {
				d := string(c) + ":\\"
				if _, err := os.Stat(d); err == nil {
					add(d, d, true, 0)
				}
			}
		} else {
			add("/", "/", true, 0)
		}
		home, _ := os.UserHomeDir()
		var places []map[string]any
		if home != "" {
			for _, n := range []string{"", "Desktop", "Documents", "Downloads", "OneDrive"} {
				p := filepath.Join(home, n)
				if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
					continue
				}
				name := n
				if n == "" {
					name = "Home"
				}
				lvl := pol.Level(p)
				_, exp := pol.ExplicitLevel(p)
				if pol.Secret(p) {
					lvl = LvlSecret
				}
				places = append(places, map[string]any{"name": name, "path": p, "dir": true, "level": lvl, "explicit": exp})
			}
		}
		return map[string]any{"path": "", "parent": "", "home": home, "entries": entries, "places": places}, nil
	}
	des, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	sort.Slice(des, func(i, j int) bool {
		if des[i].IsDir() != des[j].IsDir() {
			return des[i].IsDir()
		}
		return strings.ToLower(des[i].Name()) < strings.ToLower(des[j].Name())
	})
	truncated := false
	for _, d := range des {
		if nm := d.Name(); strings.HasPrefix(nm, "$") || nm == "System Volume Information" || (d.IsDir() && strings.HasPrefix(nm, ".")) {
			continue
		}
		if len(entries) >= 500 {
			truncated = true
			break
		}
		var size int64
		if !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				size = fi.Size()
			}
		}
		add(filepath.Join(path, d.Name()), d.Name(), d.IsDir(), size)
	}
	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	return map[string]any{"path": path, "parent": parent, "entries": entries, "truncated": truncated,
		"level": pol.Level(path)}, nil
}
