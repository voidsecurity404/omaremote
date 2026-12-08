package terminal

import "regexp"

// Shells and TUIs ask the terminal questions at startup (fish 4 waits up to
// 10 s for an answer to "Primary Device Attributes" before it shows a
// prompt). Two consequences for a terminal that keeps running without a
// viewer and replays its scrollback on reattach:
//
//   - With nobody attached there is no terminal emulator to answer, so the
//     session answers DA1 itself and the shell starts at once.
//   - Replaying old questions to a newly attached xterm.js would make it
//     answer them again, typing stray escape sequences into the shell. The
//     replay therefore drops terminal queries; live output keeps them, so an
//     attached viewer answers in real time.

// daQuery matches a Primary Device Attributes request: CSI c or CSI 0 c.
var daQuery = regexp.MustCompile(`\x1b\[0?c`)

// daAnswer is what xterm.js replies (VT100 with advanced video option).
var daAnswer = []byte("\x1b[?1;2c")

// replayQueries matches requests that make a terminal emulator reply.
var replayQueries = regexp.MustCompile(
	`\x1b\[[>=]?0?c` + // DA1 / DA2 / DA3
		`|\x1b\[[56]n` + // device status, cursor position
		`|\x1b\[\?6n` + // DEC cursor position
		`|\x1b\[\?u` + // kitty keyboard protocol query
		`|\x1b\[>0?q` + // XTVERSION
		`|\x1b\[\??[0-9;]*\$p` + // DECRQM mode queries
		`|\x1b\[1[48]t` + // window/text area size in pixels/chars
		`|\x1b\][0-9]+(?:;[0-9]+)*;\?(?:\x07|\x1b\\)` + // OSC colour queries (4, 10, 11, 12…)
		`|\x1bP\+q[0-9A-Fa-f;]*\x1b\\` + // XTGETTCAP
		`|\x1bP\$q[^\x1b]*\x1b\\`, // DECRQSS
)

// sanitizeReplay removes terminal queries from replayed scrollback.
func sanitizeReplay(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	return replayQueries.ReplaceAll(b, nil)
}
