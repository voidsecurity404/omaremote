package main

import (
	"encoding/json"
	"io"
	"os"
	"time"

	"omaremote/internal/control"
	"omaremote/internal/daemon"
)

// runClaudeEvent passes a Claude Code hook on to the daemon. It always
// succeeds silently: a failing hook would show up in the user's conversation.
func runClaudeEvent() {
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
	if err != nil {
		return
	}
	var e daemon.ClaudeEvent
	if json.Unmarshal(b, &e) != nil {
		return
	}
	e.Terminal = os.Getenv("OMAREMOTE_TERMINAL")
	if r := []rune(e.Answer); len(r) > 100_000 {
		e.Answer = string(r[:100_000])
	}
	c, err := control.Dial()
	if err != nil {
		return
	}
	defer c.Close()
	_ = c.Call("claude_event", e, nil, 5*time.Second)
}
