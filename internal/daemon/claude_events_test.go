package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omaremote/internal/config"
	"omaremote/internal/core"
	"omaremote/internal/faketg"
)

// argsClaude is a stand-in that notes its arguments. It ends at once when
// asked to go on with the conversation "gone".
func argsClaude(t *testing.T, e *env) (path, log string) {
	t.Helper()
	path, log = filepath.Join(e.home, "claude"), filepath.Join(e.home, "claude.args")
	script := "#!/bin/bash\necho \"$*\" >>'" + log + "'\n[[ $* == *'--resume gone'* ]] && exit 1\nexec cat\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, log
}

func (e *env) claudeEvent(ev ClaudeEvent) {
	e.t.Helper()
	b, _ := json.Marshal(ev)
	if _, err := e.app.HandleControl(context.Background(), "claude_event", b); err != nil {
		e.t.Fatal(err)
	}
}

func lastRun(log string) string {
	b, _ := os.ReadFile(log)
	l := strings.Split(strings.TrimSpace(string(b)), "\n")
	return l[len(l)-1]
}

func TestClaudeGoesOnWithItsConversation(t *testing.T) {
	e := start(t)
	cmd, log := argsClaude(t, e)
	setClaude(t, e, config.ClaudeConfig{Enabled: true, Dir: t.TempDir(), Command: cmd})
	next := func(old string) core.ClaudeState {
		return waitClaude(t, e, "next", func(st core.ClaudeState) bool {
			time.Sleep(100 * time.Millisecond)
			return running(st) && st.ID != old && st.Error == ""
		})
	}
	st := next("")
	if a := lastRun(log); strings.Contains(a, "--resume") || !strings.Contains(a, "claude-event") {
		t.Fatalf("first start: %s", a)
	}
	// Opened but not used: there is nothing to go on with.
	e.claudeEvent(ClaudeEvent{Terminal: st.ID, Event: "SessionStart", Source: "startup", Session: "empty"})
	e.app.RestartClaude("test", false)
	if st = next(st.ID); strings.Contains(lastRun(log), "--resume") {
		t.Fatalf("resumed an empty conversation: %s", lastRun(log))
	}
	e.claudeEvent(ClaudeEvent{Terminal: st.ID, Event: "UserPromptSubmit", Session: "abc"})
	e.claudeEvent(ClaudeEvent{Terminal: "another", Event: "UserPromptSubmit", Session: "stray"})
	e.app.RestartClaude("test", false)
	if st = next(st.ID); !strings.HasSuffix(lastRun(log), "--resume abc") {
		t.Fatalf("did not go on: %s", lastRun(log))
	}
	e.app.RestartClaude("test", true)
	if st = next(st.ID); strings.Contains(lastRun(log), "--resume") {
		t.Fatalf("a new conversation was asked for: %s", lastRun(log))
	}
	// A conversation that no longer exists must not keep Claude from starting.
	e.claudeEvent(ClaudeEvent{Terminal: st.ID, Event: "Stop", Session: "gone"})
	e.app.RestartClaude("test", false)
	st = next(st.ID)
	time.Sleep(300 * time.Millisecond)
	if st = e.app.Claude(); !running(st) || st.Error != "" || strings.Contains(lastRun(log), "--resume") {
		t.Fatalf("stuck on a lost conversation: %+v %s", st, lastRun(log))
	}
}

func TestClaudeNotices(t *testing.T) {
	e := start(t)
	setClaude(t, e, config.ClaudeConfig{Enabled: true, Dir: "/", Command: fakeClaude(t, e)})
	st := waitClaude(t, e, "start", running)
	for i := 0; e.app.Notifier() == nil && i < 200; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	sent := func(what string) bool {
		_, ok := e.fake.WaitFor(e.since, time.Second, func(c faketg.Call) bool {
			b, _ := json.Marshal(c.Params)
			return c.Method == "sendMessage" && strings.Contains(string(b), what)
		})
		e.since = e.fake.LastSeq()
		return ok
	}
	stop := ClaudeEvent{Terminal: st.ID, Event: "Stop", Session: "s", Answer: "All tests pass"}
	e.claudeEvent(stop)
	if !sent("All tests pass") {
		t.Fatal("no message when Claude finished")
	}
	if e.app.ClaudeAnswer() != "All tests pass" {
		t.Fatal("answer not kept")
	}
	e.claudeEvent(ClaudeEvent{Terminal: st.ID, Event: "Notification", Type: "permission_prompt", Message: "needs permission"})
	if !sent("needs permission") {
		t.Fatal("no message when Claude asks")
	}
	e.claudeEvent(ClaudeEvent{Terminal: st.ID, Event: "Notification", Type: "idle_prompt", Message: "idle"})
	s := e.app.terms.Get(st.ID)
	s.Watch(1)
	e.claudeEvent(stop)
	if sent("idle") || sent("All tests pass") {
		t.Fatal("message although nothing is asked, or while somebody is looking")
	}
	s.Watch(-1)
	// Turning messages off must not restart Claude.
	setClaude(t, e, config.ClaudeConfig{Enabled: true, Dir: "/", Command: fakeClaude(t, e), NoNotify: true})
	e.claudeEvent(stop)
	if sent("All tests pass") {
		t.Fatal("message although turned off")
	}
	if now := e.app.Claude(); now.ID != st.ID {
		t.Fatal("restarted by the message setting")
	}
}

func TestClaudeEditsCanBeTakenBack(t *testing.T) {
	e := start(t)
	cmd, log := argsClaude(t, e)
	setClaude(t, e, config.ClaudeConfig{Enabled: true, Dir: t.TempDir(), Command: cmd})
	st := waitClaude(t, e, "running", running)
	f := filepath.Join(t.TempDir(), "a.txt")
	_ = os.WriteFile(f, []byte("old\n"), 0o644)
	ev := ClaudeEvent{Terminal: st.ID, Event: "PreToolUse"}
	ev.Tool.File = f
	e.claudeEvent(ev)
	_ = os.WriteFile(f, []byte("new\n"), 0o644)
	l := e.app.Changes().List(context.Background())
	if len(l) != 1 || l[0].Added != 1 || l[0].Removed != 1 {
		t.Fatalf("%+v", l)
	}
	if _, err := e.app.Changes().Undo(l[0].ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != "old\n" {
		t.Fatalf("%q", b)
	}
	time.Sleep(200 * time.Millisecond)
	if a := lastRun(log); !strings.Contains(a, `"PreToolUse":[{"matcher":"Edit|`) || !strings.Contains(a, `"async":false`) {
		t.Fatalf("hook not asked for: %s", a)
	}
}
