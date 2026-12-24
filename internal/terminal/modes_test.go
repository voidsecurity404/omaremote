package terminal

import (
	"bytes"
	"strings"
	"testing"
)

// A full-screen program sets its modes once, at the start. They must reach a
// viewer who attaches after that part of the output was dropped, or the
// program's screen can no longer be scrolled.
func TestModesSurviveTrimming(t *testing.T) {
	s := &Session{}
	s.keep([]byte("\x1b[?1049h\x1b[?1000;1006h\x1b[?25l\x1b[?2004h"))
	s.keep([]byte("\x1b[?25h"))
	for i := 0; i < 20; i++ {
		s.keep([]byte(strings.Repeat("x", 32<<10)))
	}
	got := s.replay()
	head := got[:bytes.IndexByte(got, 'x')]
	if string(head) != "\x1b[?1049h\x1b[?25h\x1b[?1000h\x1b[?1006h\x1b[?2004h" {
		t.Fatalf("replay starts with %q", head)
	}
	if len(got) > scrollback+100 {
		t.Fatalf("replay is %d bytes", len(got))
	}
}

func TestModeCutInHalf(t *testing.T) {
	s := &Session{}
	s.keep([]byte("ab\x1b[?1000h"))
	s.keep(bytes.Repeat([]byte("x"), scrollback-4)) // the cut falls inside the sequence
	if got := s.replay(); !bytes.HasPrefix(got, []byte("\x1b[?1000hx")) {
		t.Fatalf("replay starts with %q", got[:20])
	}
}
