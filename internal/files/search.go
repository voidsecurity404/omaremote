package files

import (
	"context"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

// MaxFound is the most a search returns.
const MaxFound = 200

// Search finds files and folders under dir whose name holds every word of
// query. It reports whether it saw everything before ctx ended or the limit
// was reached.
func Search(ctx context.Context, dir, query string, hidden bool) (found []Entry, complete bool, err error) {
	dir, err = Clean(dir)
	if err != nil {
		return nil, false, err
	}
	if _, err := os.ReadDir(dir); err != nil {
		return nil, false, err
	}
	words := strings.Fields(strings.ToLower(query))
	found, complete = []Entry{}, true
	if len(words) == 0 {
		return found, true, nil
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, werr error) error {
		if ctx.Err() != nil || len(found) >= MaxFound {
			complete = false
			return fs.SkipAll
		}
		if werr != nil || p == dir {
			return nil // unreadable folders are passed over
		}
		if p == "/proc" || p == "/sys" || p == "/dev" || p == "/run" {
			return fs.SkipDir
		}
		name := strings.ToLower(d.Name())
		if !hidden && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		for _, w := range words {
			if !strings.Contains(name, w) {
				return nil
			}
		}
		e := Entry{Name: d.Name(), Path: p, IsDir: d.IsDir(), Hidden: strings.HasPrefix(name, "."), Symlink: d.Type()&fs.ModeSymlink != 0}
		if info, err := os.Stat(p); err == nil {
			e.Size, e.Mode, e.ModTime, e.IsDir = info.Size(), info.Mode().String(), info.ModTime(), info.IsDir()
		}
		if !e.IsDir {
			e.Mime = mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
		}
		found = append(found, e)
		return nil
	})
	return found, complete, nil
}
