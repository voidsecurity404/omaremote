package files

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWriteZip(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "real")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"a.txt": 0o600, "locked": 0} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("hello"), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(dir, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"real", "link"} {
		var b bytes.Buffer
		if err := WriteZip(&b, filepath.Join(root, name), 1<<20); err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, f := range z.File {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			c, _ := io.ReadAll(r)
			got[f.Name] = string(c)
		}
		if got[name+"/a.txt"] != "hello" {
			t.Fatalf("%s: %v", name, got)
		}
		if os.Getuid() != 0 {
			if _, ok := got[name+"/locked"]; ok || !strings.Contains(got[SkippedName], name+"/locked") {
				t.Fatalf("unreadable file not reported: %v", got)
			}
		}
	}
	// Over the limit: an error, and no archive that looks complete.
	var b bytes.Buffer
	if err := WriteZip(&b, dir, 2); err == nil {
		t.Fatal("no error over the size limit")
	}
	if _, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len())); err == nil {
		t.Fatal("a cut-off archive opens as a complete one")
	}
}

func TestSafeNameKeepsLettersWhole(t *testing.T) {
	for _, pad := range []string{"", "a"} {
		n := SafeName(pad + strings.Repeat("ш", 150) + ".txt")
		if !utf8.ValidString(n) || len(n) > 200 || !strings.HasSuffix(n, "ш.txt") {
			t.Fatalf("SafeName = %q", n)
		}
	}
}
