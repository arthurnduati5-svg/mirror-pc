package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Audit is an append-only, hash-chained JSONL log. Editing or deleting a line breaks the chain.
type Audit struct {
	mu   sync.Mutex
	f    *os.File
	path string
	seq  int
	prev string
}

type auditEntry struct {
	Seq  int            `json:"seq"`
	TS   string         `json:"ts"`
	Kind string         `json:"kind"`
	Data map[string]any `json:"data"`
	Prev string         `json:"prev"`
	Hash string         `json:"hash"`
}

func entryHash(prev string, seq int, ts, kind string, data map[string]any) string {
	b, _ := json.Marshal(map[string]any{"seq": seq, "ts": ts, "kind": kind, "data": data})
	h := sha256.Sum256(append([]byte(prev), b...))
	return hex.EncodeToString(h[:])
}

func OpenAudit(dir string) (*Audit, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "audit.jsonl")
	a := &Audit{path: p, prev: "genesis"}
	if f, err := os.Open(p); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		for sc.Scan() {
			var e auditEntry
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				a.seq, a.prev = e.Seq, e.Hash
			}
		}
		f.Close()
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	a.f = f
	return a, nil
}

func (a *Audit) Log(kind string, data map[string]any) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seq++
	ts := time.Now().UTC().Format(time.RFC3339)
	if data == nil {
		data = map[string]any{}
	}
	e := auditEntry{Seq: a.seq, TS: ts, Kind: kind, Data: data, Prev: a.prev}
	e.Hash = entryHash(a.prev, e.Seq, ts, kind, data)
	a.prev = e.Hash
	b, _ := json.Marshal(e)
	_, _ = a.f.Write(append(b, '\n'))
}

// Verify re-computes the whole chain. Returns the number of entries or the first broken line.
func VerifyAudit(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	prev, n := "genesis", 0
	for sc.Scan() {
		var e auditEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return n, fmt.Errorf("line %d is not valid", n+1)
		}
		n++
		if e.Prev != prev || e.Hash != entryHash(prev, e.Seq, e.TS, e.Kind, e.Data) {
			return n, fmt.Errorf("log was altered at entry %d", e.Seq)
		}
		prev = e.Hash
	}
	return n, nil
}

func (a *Audit) Tail(n int) []auditEntry {
	f, err := os.Open(a.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var all []auditEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		var e auditEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			all = append(all, e)
			if len(all) > n*4 {
				all = all[len(all)-n:]
			}
		}
	}
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all
}
