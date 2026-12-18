package bot

import (
	"testing"
	"unicode/utf8"
)

func TestCmdArgs(t *testing.T) {
	for _, c := range []struct{ in, cmd, args string }{
		{"/sh ls -la", "sh", "ls -la"},
		{"/sh\nls", "sh", "ls"},
		{"/SS@my_bot  DP-1 ", "ss", "DP-1"},
		{"/menu", "menu", ""},
		{"hello", "", "hello"},
	} {
		cmd, args := cmdArgs(c.in)
		if cmd != c.cmd || args != c.args {
			t.Errorf("cmdArgs(%q) = %q, %q; want %q, %q", c.in, cmd, args, c.cmd, c.args)
		}
	}
}

func TestTrimKeepsUTF8(t *testing.T) {
	s := "Привет, мир"
	for n := 1; n < len(s); n++ {
		if got := trimTo(s, n); !utf8.ValidString(got) {
			t.Fatalf("trimTo(%q, %d) = %q is not valid UTF-8", s, n, got)
		}
		if got := tail(s, n); !utf8.ValidString(got) {
			t.Fatalf("tail(%q, %d) = %q is not valid UTF-8", s, n, got)
		}
	}
}

func TestLooksLikePIN(t *testing.T) {
	for in, want := range map[string]bool{"1234": true, "123456789012": true, "123": false, "1234567890123": false, "12a4": false, "": false, "ls -la": false} {
		if got := looksLikePIN(in); got != want {
			t.Errorf("looksLikePIN(%q) = %v, want %v", in, got, want)
		}
	}
}
