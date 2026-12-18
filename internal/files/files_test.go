package files

import (
	"os"
	"path/filepath"
	"testing"
)

// protected is checked on its own: Trash itself must never be pointed at
// real folders from a test.
func TestProtected(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	for _, p := range []string{"/", home, filepath.Dir(home)} {
		if !protected(p) {
			t.Errorf("protected(%q) = false, want true", p)
		}
	}
	for _, p := range []string{filepath.Join(home, "Downloads"), filepath.Join(home, ".cache", "x"), "/tmp/x"} {
		if protected(p) {
			t.Errorf("protected(%q) = true, want false", p)
		}
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd": "passwd",
		`..\..\x.txt`:      "x.txt",
		"a\x00b\nc.txt":    "abc.txt",
	} {
		if got := SafeName(in); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SafeName(".."); got == ".." || got == "" {
		t.Errorf("SafeName(..) = %q", got)
	}
}
