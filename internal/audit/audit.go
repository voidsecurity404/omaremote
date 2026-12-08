// Package audit records every remote action in an append-only JSON-lines
// file, keeping the newest entries in memory for quick display.
package audit

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"omaremote/internal/events"
)

// Sources of an action.
const (
	SourceBot    = "bot"
	SourceWebApp = "webapp"
	SourcePanel  = "panel"
	SourceSystem = "system"
)

// Entry is one audited action.
type Entry struct {
	Time   time.Time `json:"time"`
	Source string    `json:"source"`
	Action string    `json:"action"`
	Detail string    `json:"detail,omitempty"`
	OK     bool      `json:"ok"`
	User   int64     `json:"user,omitempty"`
}

const (
	ringSize    = 500
	maxFileSize = 4 << 20
	maxDetail   = 512
)

// Log is safe for concurrent use.
type Log struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	size    int64
	ring    []Entry
	updates *events.Hub[Entry]
}

// Open opens (creating) the log at path and loads its tail.
func Open(path string) (*Log, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := &Log{path: path, updates: events.NewHub[Entry]()}
	l.loadTail()
	if err := l.openFile(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Log) openFile() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *Log) loadTail() {
	f, err := os.Open(l.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			l.push(e)
		}
	}
}

func (l *Log) push(e Entry) {
	l.ring = append(l.ring, e)
	if len(l.ring) > ringSize {
		l.ring = append([]Entry(nil), l.ring[len(l.ring)-ringSize:]...)
	}
}

// Add records an entry. Failures to write are not fatal: the in-memory copy
// is kept so the action is still visible.
func (l *Log) Add(e Entry) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.Detail = truncate(e.Detail, maxDetail)
	b, _ := json.Marshal(e)
	b = append(b, '\n')
	l.mu.Lock()
	l.push(e)
	if l.f != nil {
		if l.size+int64(len(b)) > maxFileSize {
			l.rotate()
		}
		if l.f != nil {
			if n, err := l.f.Write(b); err == nil {
				l.size += int64(n)
			}
		}
	}
	l.mu.Unlock()
	l.updates.Publish(e)
}

func (l *Log) rotate() {
	l.f.Close()
	l.f = nil
	_ = os.Rename(l.path, l.path+".1")
	_ = l.openFile()
}

// Recent returns up to n newest entries, newest first.
func (l *Log) Recent(n int) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || n > len(l.ring) {
		n = len(l.ring)
	}
	out := make([]Entry, 0, n)
	for i := len(l.ring) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, l.ring[i])
	}
	return out
}

// Subscribe streams new entries.
func (l *Log) Subscribe() (<-chan Entry, func()) { return l.updates.Subscribe() }

// Close flushes and closes the file.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) && len(s) > 0 {
		s = s[:len(s)-1]
	}
	return s + "…"
}
