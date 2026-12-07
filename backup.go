package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	snapMaxFiles = 8000
	snapMaxBytes = 400 << 20
	trashMaxSize = 500 << 20
)

var skipDirs = map[string]bool{"node_modules": true, ".venv": true, "venv": true, "__pycache__": true, ".cache": true}

// Backups keeps copy-before-write backups per task so everything can be undone.
type Backups struct {
	root string
	mu   sync.Mutex
	seen map[string]map[string]bool
}

type bkEntry struct {
	Path    string `json:"path"`
	Backup  string `json:"backup"` // file or directory copy inside the task dir ("" if it did not exist)
	Existed bool   `json:"existed"`
}

type snapFile struct {
	Backup string    `json:"backup"`
	Size   int64     `json:"size"`
	MTime  time.Time `json:"mtime"`
}

type snapshot struct {
	Roots []string            `json:"roots"`
	Files map[string]snapFile `json:"files"`
}

func NewBackups(dir string) *Backups {
	return &Backups{root: filepath.Join(dir, "backups"), seen: map[string]map[string]bool{}}
}

func (b *Backups) taskDir(id string) string { return filepath.Join(b.root, id) }

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, st.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyTree(src, dst string, limit int64) (int64, error) {
	var total int64
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(t, 0o700)
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		if limit > 0 && total > limit {
			return fmt.Errorf("too large to back up")
		}
		return copyFile(p, t)
	})
	return total, err
}

func (b *Backups) record(id string, e bkEntry) error {
	f, err := os.OpenFile(filepath.Join(b.taskDir(id), "entries.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	j, _ := json.Marshal(e)
	_, err = f.Write(append(j, '\n'))
	return err
}

func (b *Backups) first(id, path string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen[id] == nil {
		b.seen[id] = map[string]bool{}
	}
	if b.seen[id][path] {
		return false
	}
	b.seen[id][path] = true
	return true
}

// BeforeWrite must be called before a file is created or overwritten.
func (b *Backups) BeforeWrite(id, path string) error {
	if !b.first(id, path) {
		return nil
	}
	if err := os.MkdirAll(b.taskDir(id), 0o700); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil { // does not exist yet: undo will delete it
		return b.record(id, bkEntry{Path: path, Existed: false})
	}
	if st.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	name := fmt.Sprintf("f%d", time.Now().UnixNano())
	if err := copyFile(path, filepath.Join(b.taskDir(id), name)); err != nil {
		return fmt.Errorf("could not back up %s first: %v", path, err)
	}
	return b.record(id, bkEntry{Path: path, Backup: name, Existed: true})
}

// Trash backs up a file or folder and then removes it (so a delete is always undoable).
func (b *Backups) Trash(id, path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !b.first(id, path) {
		return os.RemoveAll(path)
	}
	if err := os.MkdirAll(b.taskDir(id), 0o700); err != nil {
		return err
	}
	name := fmt.Sprintf("d%d", time.Now().UnixNano())
	dst := filepath.Join(b.taskDir(id), name)
	if st.IsDir() {
		if _, err := copyTree(path, dst, trashMaxSize); err != nil {
			os.RemoveAll(dst)
			return fmt.Errorf("%s is too large to delete safely (over 500 MB); ask the owner to do it", path)
		}
	} else if err := copyFile(path, dst); err != nil {
		return err
	}
	if err := b.record(id, bkEntry{Path: path, Backup: name, Existed: true}); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func (b *Backups) readEntries(id string) []bkEntry {
	f, err := os.Open(filepath.Join(b.taskDir(id), "entries.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []bkEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		var e bkEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

func (b *Backups) Count(id string) int {
	n := len(b.readEntries(id))
	if _, err := os.Stat(filepath.Join(b.taskDir(id), "snapshot.json")); err == nil {
		n++
	}
	return n
}

// Snapshot copies the task folders (size-capped) so shell changes can be undone.
// Returns a note when the folders are too large to snapshot.
func (b *Backups) Snapshot(id string, roots []string, skip func(string) bool) (string, error) {
	dir := b.taskDir(id)
	if _, err := os.Stat(filepath.Join(dir, "snapshot.json")); err == nil {
		return "", nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	snap := snapshot{Files: map[string]snapFile{}}
	var files int
	var bytes int64
	var paths []string
	for _, root := range roots {
		root = filepath.Clean(root)
		snap.Roots = append(snap.Roots, root)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if skipDirs[d.Name()] || (skip != nil && skip(p)) {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || (skip != nil && skip(p)) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			files++
			bytes += info.Size()
			if files > snapMaxFiles || bytes > snapMaxBytes {
				return fs.SkipAll
			}
			paths = append(paths, p)
			snap.Files[p] = snapFile{Size: info.Size(), MTime: info.ModTime()}
			return nil
		})
	}
	if files > snapMaxFiles || bytes > snapMaxBytes {
		return "folders are too large to snapshot (over 8000 files or 400 MB): shell changes cannot be undone automatically, file-tool changes still can", nil
	}
	for i, p := range paths {
		name := fmt.Sprintf("s%d", i)
		if err := copyFile(p, filepath.Join(dir, "snap", name)); err != nil {
			delete(snap.Files, p)
			continue
		}
		sf := snap.Files[p]
		sf.Backup = name
		snap.Files[p] = sf
	}
	j, _ := json.Marshal(snap)
	return "", os.WriteFile(filepath.Join(dir, "snapshot.json"), j, 0o600)
}

func (b *Backups) loadSnap(id string) *snapshot {
	j, err := os.ReadFile(filepath.Join(b.taskDir(id), "snapshot.json"))
	if err != nil {
		return nil
	}
	var s snapshot
	if json.Unmarshal(j, &s) != nil {
		return nil
	}
	return &s
}

// Changes lists files changed since the snapshot (capped list).
func (b *Backups) Changes(id string, skip func(string) bool) []string {
	s := b.loadSnap(id)
	if s == nil {
		return nil
	}
	var out []string
	cur := map[string]bool{}
	for _, root := range s.Roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if skipDirs[d.Name()] || (skip != nil && skip(p)) {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || (skip != nil && skip(p)) {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			cur[p] = true
			old, ok := s.Files[p]
			switch {
			case !ok:
				out = append(out, "+ "+p)
			case old.Size != info.Size() || !old.MTime.Equal(info.ModTime()):
				out = append(out, "~ "+p)
			}
			return nil
		})
	}
	for p := range s.Files {
		if !cur[p] {
			out = append(out, "- "+p)
		}
	}
	return out
}

// Undo restores everything this task changed. Returns the number of restored and removed paths.
func (b *Backups) Undo(id string, skip func(string) bool) (restored, removed int, err error) {
	dir := b.taskDir(id)
	// 1. per-file entries, newest first so the earliest backup wins
	entries := b.readEntries(id)
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if !e.Existed {
			if os.RemoveAll(e.Path) == nil {
				removed++
			}
			continue
		}
		src := filepath.Join(dir, e.Backup)
		st, serr := os.Stat(src)
		if serr != nil {
			continue
		}
		_ = os.RemoveAll(e.Path)
		if st.IsDir() {
			if _, cerr := copyTree(src, e.Path, 0); cerr == nil {
				restored++
			}
		} else if copyFile(src, e.Path) == nil {
			restored++
		}
	}
	// 2. folder snapshot
	if s := b.loadSnap(id); s != nil {
		cur := map[string]bool{}
		for _, root := range s.Roots {
			_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if skipDirs[d.Name()] || (skip != nil && skip(p)) {
						return filepath.SkipDir
					}
					return nil
				}
				if !d.Type().IsRegular() || (skip != nil && skip(p)) {
					return nil
				}
				cur[p] = true
				if _, ok := s.Files[p]; !ok {
					if os.Remove(p) == nil {
						removed++
					}
				}
				return nil
			})
		}
		for p, sf := range s.Files {
			info, serr := os.Stat(p)
			if serr == nil && info.Size() == sf.Size && info.ModTime().Equal(sf.MTime) {
				continue
			}
			if copyFile(filepath.Join(dir, "snap", sf.Backup), p) == nil {
				_ = os.Chtimes(p, sf.MTime, sf.MTime)
				restored++
			}
		}
	}
	b.mu.Lock()
	delete(b.seen, id)
	b.mu.Unlock()
	return restored, removed, nil
}

// Purge deletes backups older than the given number of days.
func (b *Backups) Purge(days int) {
	ents, err := os.ReadDir(b.root)
	if err != nil {
		return
	}
	cut := time.Now().AddDate(0, 0, -days)
	for _, e := range ents {
		if info, err := e.Info(); err == nil && info.ModTime().Before(cut) && strings.HasPrefix(e.Name(), "t_") {
			_ = os.RemoveAll(filepath.Join(b.root, e.Name()))
		}
	}
}
