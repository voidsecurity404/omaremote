package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omaremote/internal/config"
	"omaremote/internal/core"
	"omaremote/internal/terminal"
)

// fakeClaude writes a stand-in that reports its folder and echoes its input.
func fakeClaude(t *testing.T, e *env) string {
	t.Helper()
	p := filepath.Join(e.home, "claude")
	if err := os.WriteFile(p, []byte("#!/bin/bash\necho \"dir=$PWD\"\nexec cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func setClaude(t *testing.T, e *env, c config.ClaudeConfig) {
	t.Helper()
	if _, err := e.app.store.Update(func(cfg *config.Config) error { cfg.Claude = c; return nil }); err != nil {
		t.Fatal(err)
	}
	e.app.SettingsChanged()
}

func waitClaude(t *testing.T, e *env, what string, ok func(core.ClaudeState) bool) core.ClaudeState {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		st := e.app.Claude()
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: state %+v", what, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func running(st core.ClaudeState) bool { return st.ID != "" }

func TestClaudeIsKeptRunning(t *testing.T) {
	e := start(t)
	dir := t.TempDir()
	setClaude(t, e, config.ClaudeConfig{Enabled: true, Dir: dir, Command: fakeClaude(t, e)})
	first := waitClaude(t, e, "start", running)

	s := e.app.terms.Get(first.ID)
	if s == nil || s.Info().Kind != terminal.KindClaude {
		t.Fatalf("session = %+v", s)
	}
	var out string
	for i := 0; i < 100 && !strings.Contains(out, "dir="+dir); i++ {
		time.Sleep(20 * time.Millisecond)
		b, _, detach := s.Attach()
		detach()
		out = string(b)
	}
	if !strings.Contains(out, "dir="+dir) {
		t.Fatalf("wrong folder: %q", out)
	}
	if n := e.app.terms.Running(); n != 0 {
		t.Fatalf("the kept session counts as an open terminal: %d", n)
	}

	// Closing it (the tab's restart button, or "revoke") brings a new one.
	e.app.terms.Kill(first.ID)
	second := waitClaude(t, e, "restart", func(st core.ClaudeState) bool { return running(st) && st.ID != first.ID })

	// Saving unrelated settings leaves it alone.
	e.app.SettingsChanged()
	time.Sleep(200 * time.Millisecond)
	if st := e.app.Claude(); st.ID != second.ID {
		t.Fatalf("restarted by an unrelated change: %+v", st)
	}

	// Turning remote access off ends it for good.
	e.app.Disable("test")
	if st := e.app.Claude(); st.ID != "" || e.app.terms.Get(second.ID) != nil {
		t.Fatalf("still running after disable: %+v", st)
	}
	e.app.SettingsChanged()
	time.Sleep(200 * time.Millisecond)
	if st := e.app.Claude(); st.ID != "" {
		t.Fatal("started while remote access is off")
	}
}

func TestClaudeProblemsAreReported(t *testing.T) {
	e := start(t)
	setClaude(t, e, config.ClaudeConfig{Enabled: true, Command: filepath.Join(e.home, "nope")})
	waitClaude(t, e, "missing", func(st core.ClaudeState) bool { return st.Error == core.ClaudeMissing })

	setClaude(t, e, config.ClaudeConfig{Enabled: true, Command: "true", Dir: "/nonexistent"})
	waitClaude(t, e, "bad dir", func(st core.ClaudeState) bool { return st.Error == core.ClaudeBadDir })

	setClaude(t, e, config.ClaudeConfig{Enabled: true, Command: "false", Dir: "/"})
	waitClaude(t, e, "exits", func(st core.ClaudeState) bool { return st.Error == core.ClaudeExited })

	setClaude(t, e, config.ClaudeConfig{})
	waitClaude(t, e, "off", func(st core.ClaudeState) bool { return !st.Enabled && st.ID == "" && st.Error == "" })
}
