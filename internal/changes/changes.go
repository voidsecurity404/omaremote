// Package changes remembers what the files Claude edits looked like before,
// so that its work can be looked through and taken back from the phone, in
// any folder, under git or not.
package changes

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"omaremote/internal/i18n"
	"omaremote/internal/paths"
)

const (
	maxFiles = 200
	maxSize  = 5 << 20   // larger files are listed, not kept
	maxDiff  = 200 << 10 // of one file, sent to the phone
)

// entry is one file. Before and After name copies in the store's folder; an
// empty name means the file did not exist.
type entry struct {
	ID     string      `json:"id"`
	Path   string      `json:"path"`
	Time   time.Time   `json:"time"`
	Before string      `json:"before,omitempty"`
	Mode   fs.FileMode `json:"mode,omitempty"`
	TooBig bool        `json:"too_big,omitempty"`
	// Undone: the file was put back; After is what Claude had made of it.
	Undone bool   `json:"undone,omitempty"`
	After  string `json:"after,omitempty"`
}

// Change is a changed file as the phone shows it.
type Change struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"` // new, edited or deleted
	Added   int       `json:"added"`
	Removed int       `json:"removed"`
	TooBig  bool      `json:"too_big"`
	Undone  bool      `json:"undone"`
	Diff    string    `json:"diff,omitempty"`
	Cut     bool      `json:"cut,omitempty"`
}

// Store keeps the copies in a folder of its own.
type Store struct {
	mu   sync.Mutex
	dir  string
	list []entry // the latest first
}

// Open reads the store in dir; a damaged list starts empty.
func Open(dir string) *Store {
	s := &Store{dir: dir}
	if b, err := os.ReadFile(s.index()); err == nil {
		_ = json.Unmarshal(b, &s.list)
	}
	return s
}

func (s *Store) index() string { return filepath.Join(s.dir, "index.json") }

func (s *Store) save() error {
	b, _ := json.Marshal(s.list)
	return paths.WriteFile(s.index(), b)
}

func (s *Store) drop(name string) {
	if name != "" {
		_ = os.Remove(filepath.Join(s.dir, name))
	}
}

// keep stores a copy of a file's content and returns its name.
func (s *Store) keep(b []byte) (string, error) {
	r := make([]byte, 12)
	_, _ = rand.Read(r)
	name := hex.EncodeToString(r)
	return name, paths.WriteFile(filepath.Join(s.dir, name), b)
}

// read returns a file's content and mode; ok is false when there is none.
func read(path string) (b []byte, mode fs.FileMode, ok, tooBig bool, err error) {
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, false, false, nil
	}
	if err != nil {
		return nil, 0, false, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, false, false, errors.New("not a regular file")
	}
	if st.Size() > maxSize {
		return nil, st.Mode().Perm(), true, true, nil
	}
	b, err = os.ReadFile(path)
	return b, st.Mode().Perm(), err == nil, false, err
}

// Before is called when Claude is about to edit path. Only the first call
// for a file counts, until its changes are accepted.
func (s *Store) Before(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("not an absolute path")
	}
	path = filepath.Clean(path)
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p // the file itself is put back, not the link to it
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.list {
		if e.Path != path {
			continue
		}
		if e.Undone {
			s.drop(e.After)
			e.Undone, e.After = false, ""
		}
		e.Time = time.Now()
		s.list = append([]entry{e}, append(s.list[:i:i], s.list[i+1:]...)...)
		return s.save()
	}
	b, mode, ok, big, err := read(path)
	if err != nil {
		return err
	}
	r := make([]byte, 6)
	_, _ = rand.Read(r)
	e := entry{ID: hex.EncodeToString(r), Path: path, Time: time.Now(), Mode: mode, TooBig: big}
	if ok && !big {
		if e.Before, err = s.keep(b); err != nil {
			return err
		}
	}
	s.list = append([]entry{e}, s.list...)
	for len(s.list) > maxFiles {
		last := s.list[len(s.list)-1]
		s.drop(last.Before)
		s.drop(last.After)
		s.list = s.list[:len(s.list)-1]
	}
	return s.save()
}

func (s *Store) content(name string) []byte {
	if name == "" {
		return nil
	}
	b, _ := os.ReadFile(filepath.Join(s.dir, name))
	return b
}

// describe compares a file with what it was; ok is false when nothing changed.
func (s *Store) describe(ctx context.Context, e entry, withDiff bool) (c Change, ok bool) {
	c = Change{ID: e.ID, Path: e.Path, Time: e.Time, Kind: "edited", TooBig: e.TooBig, Undone: e.Undone}
	now, _, exists, big, err := read(e.Path)
	if err != nil {
		return c, false
	}
	hasNow := exists
	if e.Undone { // show what was taken back
		now, hasNow, big = s.content(e.After), e.After != "", false
	}
	if e.TooBig || big {
		c.TooBig = true
		return c, true
	}
	switch {
	case e.Before == "" && !hasNow:
		return c, false
	case e.Before == "":
		c.Kind = "new"
	case !hasNow:
		c.Kind = "deleted"
	}
	before := s.content(e.Before)
	if c.Kind == "edited" && bytes.Equal(before, now) {
		return c, false
	}
	d := diff(ctx, before, now)
	for _, l := range strings.Split(d, "\n") {
		if strings.HasPrefix(l, "+") {
			c.Added++
		} else if strings.HasPrefix(l, "-") {
			c.Removed++
		}
	}
	if withDiff {
		if len(d) > maxDiff {
			d, c.Cut = strings.ToValidUTF8(d[:maxDiff], ""), true
		}
		c.Diff = d
	}
	return c, true
}

// diff returns the hunks between two texts, without the file names. For
// binary files it is empty.
func diff(ctx context.Context, a, b []byte) string {
	if bytes.IndexByte(a, 0) >= 0 || bytes.IndexByte(b, 0) >= 0 {
		return ""
	}
	tmp, err := os.MkdirTemp("", "omaremote-diff-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmp)
	fa, fb := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	if os.WriteFile(fa, a, 0o600) != nil || os.WriteFile(fb, b, 0o600) != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "diff", "-a", "-U3", "--", fa, fb).Output() // exit code 1: they differ
	s := string(out)
	for range 2 { // the --- and +++ lines
		_, s, _ = strings.Cut(s, "\n")
	}
	return strings.ToValidUTF8(strings.TrimSuffix(s, "\n"), "�")
}

// List returns the files that differ from what they were.
func (s *Store) List(ctx context.Context) []Change {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Change{}
	for _, e := range s.list {
		if c, ok := s.describe(ctx, e, false); ok {
			out = append(out, c)
		}
	}
	return out
}

func (s *Store) find(id string) int {
	for i, e := range s.list {
		if e.ID == id {
			return i
		}
	}
	return -1
}

var errGone = i18n.Err("err.change_gone")

// Get returns one file with its diff.
func (s *Store) Get(ctx context.Context, id string) (Change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.find(id); i >= 0 {
		if c, ok := s.describe(ctx, s.list[i], true); ok {
			return c, nil
		}
	}
	return Change{}, errGone
}

// Undo puts a file back as it was. What it was replaced by is kept, so that
// Redo can bring it back.
func (s *Store) Undo(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.find(id)
	if i < 0 || s.list[i].Undone {
		return "", errGone
	}
	e := s.list[i]
	now, mode, exists, big, err := read(e.Path)
	if err != nil {
		return e.Path, err
	}
	if e.TooBig || big {
		return e.Path, i18n.Err("err.change_big")
	}
	if exists {
		if e.After, err = s.keep(now); err != nil {
			return e.Path, err
		}
	}
	e.Undone = true
	if e.Mode == 0 {
		e.Mode = mode
	}
	// Written down first: whatever happens next, nothing is lost.
	s.list[i] = e
	if err := s.save(); err != nil {
		return e.Path, err
	}
	return e.Path, s.put(e, e.Before)
}

// Redo brings back what Undo took away.
func (s *Store) Redo(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.find(id)
	if i < 0 || !s.list[i].Undone {
		return "", errGone
	}
	e := s.list[i]
	// Edited since by someone else: their work must not be overwritten.
	if now, _, exists, _, err := read(e.Path); err != nil || exists != (e.Before != "") || !bytes.Equal(now, s.content(e.Before)) {
		return e.Path, i18n.Err("err.change_edited")
	}
	if err := s.put(e, e.After); err != nil {
		return e.Path, err
	}
	s.drop(e.After)
	e.Undone, e.After = false, ""
	s.list[i] = e
	return e.Path, s.save()
}

// put makes the file what the named copy holds ("" removes it).
func (s *Store) put(e entry, name string) error {
	if name == "" {
		if err := os.Remove(e.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(e.Path), 0o755); err != nil {
		return err
	}
	mode := e.Mode
	if mode == 0 {
		mode = 0o644
	}
	// Beside the file, then moved over it: never half written.
	f, err := os.CreateTemp(filepath.Dir(e.Path), ".omaremote-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	err = errors.Join(err, f.Chmod(mode), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), e.Path)
}

// Accept forgets the listed files' old versions; the files stay as they are.
// Only what the phone has shown is named, so an edit made meanwhile stays.
func (s *Store) Accept(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := []entry{}
	gone := []entry{}
	for _, e := range s.list {
		named := false
		for _, id := range ids {
			named = named || id == e.ID
		}
		if named {
			gone = append(gone, e)
		} else {
			keep = append(keep, e)
		}
	}
	s.list = keep
	if err := s.save(); err != nil {
		return err
	}
	for _, e := range gone {
		s.drop(e.Before)
		s.drop(e.After)
	}
	return nil
}
