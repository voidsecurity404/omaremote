package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInteractiveShellFromTerminalConfig(t *testing.T) {
	shells, err := os.ReadFile("/etc/shells")
	if err != nil {
		t.Skip("no /etc/shells")
	}
	var shell string
	for _, c := range []string{"/usr/bin/bash", "/bin/bash", "/usr/bin/sh", "/bin/sh"} {
		if st, err := os.Stat(c); err == nil && !st.IsDir() && containsLine(string(shells), c) {
			shell = c
			break
		}
	}
	if shell == "" {
		t.Skip("no usable shell listed in /etc/shells")
	}
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := os.MkdirAll(filepath.Join(cfg, "foot"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(cfg, "foot", "foot.ini"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[main]\nshell=" + shell + "\nfont=mono:size=11\n")
	if got := InteractiveShell(); got != shell {
		t.Fatalf("InteractiveShell = %q, want %q", got, shell)
	}
	// Unlisted or relative shells are ignored in favour of the login shell.
	write("shell=/tmp/evil-shell\n")
	if got := InteractiveShell(); got != LoginShell() {
		t.Fatalf("untrusted shell used: %q", got)
	}
	write("shell=fish\n")
	if got := InteractiveShell(); got != LoginShell() {
		t.Fatalf("relative shell used: %q", got)
	}
}

func containsLine(s, line string) bool {
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}
