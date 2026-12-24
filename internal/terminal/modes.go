package terminal

import (
	"regexp"
	"strconv"
	"strings"
)

// A full-screen program (Claude Code, vim, htop) switches the terminal to its
// own screen and turns mouse reports on once, when it starts. Only the last
// part of the output is kept, so for a long session those switches are gone
// when a viewer attaches: its terminal would not know that the program wants
// mouse reports, and nothing could be scrolled. The modes set by dropped
// output are therefore remembered and put in front of the replay.

// keptModes are the DEC private modes a new viewer has to know about, in the
// order they are replayed: the screen first.
var keptModes = []int{1049, 1047, 47, 1, 7, 25, 9, 1000, 1002, 1003, 1004, 1005, 1006, 1015, 1016, 2004}

// modeChange matches "set/reset private modes" and a full terminal reset.
var modeChange = regexp.MustCompile(`\x1b\[\?([0-9;]+)([hl])|\x1bc`)

// maxModeChange is longer than any mode change a program sends.
const maxModeChange = 64

// keep appends output to the replay buffer, dropping the oldest part above
// the limit. The caller holds s.mu.
func (s *Session) keep(chunk []byte) {
	s.buf = append(s.buf, chunk...)
	cut := len(s.buf) - scrollback
	if cut <= 0 {
		return
	}
	for _, m := range modeChange.FindAllSubmatchIndex(s.buf[:min(cut+maxModeChange, len(s.buf))], -1) {
		if m[0] >= cut {
			break
		}
		cut = max(cut, m[1]) // never leave half a sequence behind
		if m[2] < 0 {
			s.modes = nil
			continue
		}
		if s.modes == nil {
			s.modes = map[int]bool{}
		}
		for _, p := range strings.Split(string(s.buf[m[2]:m[3]]), ";") {
			if n, err := strconv.Atoi(p); err == nil {
				s.modes[n] = s.buf[m[4]] == 'h'
			}
		}
	}
	s.buf = append([]byte(nil), s.buf[cut:]...)
}

// replay returns what a new viewer is shown first. The caller holds s.mu.
func (s *Session) replay() []byte {
	var out []byte
	for _, n := range keptModes {
		if on, ok := s.modes[n]; ok {
			end := byte('l')
			if on {
				end = 'h'
			}
			out = append(strconv.AppendInt(append(out, "\x1b[?"...), int64(n), 10), end)
		}
	}
	return append(out, sanitizeReplay(s.buf)...)
}
