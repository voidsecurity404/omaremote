// Package files implements the remote file manager.
package files

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"omaremote/internal/config"
	"omaremote/internal/desktop"
	"omaremote/internal/i18n"
)

// Entry is a directory listing row.
type Entry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"mod_time"`
	IsDir   bool      `json:"is_dir"`
	Symlink bool      `json:"symlink"`
	Hidden  bool      `json:"hidden"`
	Mime    string    `json:"mime,omitempty"`
}

// Listing is a directory with its entries.
type Listing struct {
	Path    string  `json:"path"`
	Parent  string  `json:"parent,omitempty"`
	Entries []Entry `json:"entries"`
	Total   int     `json:"total"`
}

const maxEntries = 5000

// Clean resolves ~ and makes p absolute and clean.
func Clean(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		p = "~"
	}
	if strings.ContainsRune(p, 0) {
		return "", i18n.Err("err.invalid_path")
	}
	p = config.ExpandHome(p)
	if !filepath.IsAbs(p) {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p)
	}
	return filepath.Clean(p), nil
}

// List reads a directory, directories first.
func List(p string, showHidden bool) (Listing, error) {
	p, err := Clean(p)
	if err != nil {
		return Listing{}, err
	}
	des, err := os.ReadDir(p)
	if err != nil {
		return Listing{}, err
	}
	l := Listing{Path: p, Total: len(des)}
	if p != "/" {
		l.Parent = filepath.Dir(p)
	}
	for _, de := range des {
		hidden := strings.HasPrefix(de.Name(), ".")
		if hidden && !showHidden {
			continue
		}
		full := filepath.Join(p, de.Name())
		e := Entry{Name: de.Name(), Path: full, Hidden: hidden, Symlink: de.Type()&fs.ModeSymlink != 0}
		info, err := os.Stat(full) // follow symlinks for type and size
		if err != nil {
			info, err = de.Info()
		}
		if err == nil {
			e.Size = info.Size()
			e.Mode = info.Mode().String()
			e.ModTime = info.ModTime()
			e.IsDir = info.IsDir()
		}
		if !e.IsDir {
			e.Mime = mime.TypeByExtension(strings.ToLower(filepath.Ext(de.Name())))
		}
		l.Entries = append(l.Entries, e)
		if len(l.Entries) >= maxEntries {
			break
		}
	}
	sort.SliceStable(l.Entries, func(i, j int) bool {
		a, b := l.Entries[i], l.Entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return l, nil
}

// Mkdir creates a directory (and parents).
func Mkdir(p string) error {
	p, err := Clean(p)
	if err != nil {
		return err
	}
	return os.MkdirAll(p, 0o755)
}

// Rename moves from to a new name in the same or another directory.
func Rename(from, to string) error {
	from, err := Clean(from)
	if err != nil {
		return err
	}
	to, err = Clean(to)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return i18n.Err("err.exists", filepath.Base(to))
	}
	return os.Rename(from, to)
}

// Trash moves p to the desktop trash. It never deletes for good: the panel
// promises the trash, and a permanent delete cannot be undone. It refuses /,
// the home directory and every folder that contains it.
func Trash(p string) error {
	p, err := Clean(p)
	if err != nil {
		return err
	}
	if protected(p) {
		return i18n.Err("err.protected_folder")
	}
	if _, err := os.Lstat(p); err != nil {
		return err
	}
	if !desktop.Has("gio") {
		return i18n.Err("err.trash_failed", "gio (glib2) is not installed")
	}
	if _, err := desktop.Output(context.Background(), 30*time.Second, "gio", "trash", "--", p); err != nil {
		return i18n.Err("err.trash_failed", strings.TrimSpace(err.Error()))
	}
	return nil
}

// protected reports whether p is /, the home directory or one of its parents.
func protected(p string) bool {
	if p == "/" {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return true
	}
	home = filepath.Clean(home)
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	candidates := []string{p}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		candidates = append(candidates, real)
	}
	for _, c := range candidates {
		if c == home || strings.HasPrefix(home, c+string(filepath.Separator)) || c == "/" {
			return true
		}
	}
	return false
}

// SaveUpload writes r to dir/name without overwriting an existing file
// (appending " (1)", " (2)"… instead) and returns the final path.
func SaveUpload(dir, name string, r io.Reader, limit int64) (string, error) {
	dir, err := Clean(dir)
	if err != nil {
		return "", err
	}
	name = SafeName(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	var f *os.File
	var path string
	for i := 0; i < 1000; i++ {
		cand := name
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		path = filepath.Join(dir, cand)
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	if f == nil {
		return "", i18n.Err("err.no_free_name")
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	cerr := f.Close()
	if err == nil && n > limit {
		err = i18n.Err("err.file_large", limit>>20)
	}
	if err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// SafeName strips directory parts and control characters from a file name.
func SafeName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == '/' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		name = "file-" + time.Now().Format("20060102-150405")
	}
	if len(name) > 200 {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = name[:200-len(ext)] + ext
	}
	return name
}

// WriteZip streams a zip of dir into w, skipping unreadable files.
func WriteZip(w io.Writer, dir string, maxBytes int64) error {
	dir, err := Clean(dir)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	var total int64
	root := filepath.Dir(dir)
	walkErr := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if d.IsDir() {
			_, err := zw.CreateHeader(&zip.FileHeader{Name: rel + "/", Modified: info.ModTime()})
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		total += info.Size()
		if total > maxBytes {
			return i18n.Err("err.folder_large", maxBytes>>20)
		}
		hdr, _ := zip.FileInfoHeader(info)
		hdr.Name = rel
		hdr.Method = zip.Deflate
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		_, err = io.Copy(fw, f)
		f.Close()
		return err
	})
	if err := zw.Close(); err != nil && walkErr == nil {
		walkErr = err
	}
	return walkErr
}
