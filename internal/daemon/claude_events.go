package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"omaremote/internal/audit"
	"omaremote/internal/i18n"
	"omaremote/internal/paths"
)

// Claude Code tells the daemon what it is doing through hooks: small commands
// it runs on certain events. They are given to the kept session only, on its
// command line, so the user's own settings and other sessions are untouched.
//
// Two things come from them: a message in the chat when Claude has finished
// or needs an answer while nobody is looking, and the id of the conversation,
// so that it goes on after the computer or omaremote restarts.

// ClaudeEvent is the part of a hook's input the daemon uses.
type ClaudeEvent struct {
	Terminal string `json:"terminal"` // the session it comes from
	Event    string `json:"hook_event_name"`
	Session  string `json:"session_id"`
	Source   string `json:"source,omitempty"`                 // SessionStart
	Answer   string `json:"last_assistant_message,omitempty"` // Stop
	Error    string `json:"error,omitempty"`                  // StopFailure
	Type     string `json:"notification_type,omitempty"`      // Notification
	Message  string `json:"message,omitempty"`                // Notification
}

// claudeEvents are the hooks that are asked for.
var claudeEvents = []string{"SessionStart", "UserPromptSubmit", "Stop", "StopFailure", "Notification"}

// claudeSettings is the --settings value that makes Claude report to exe.
func claudeSettings(exe string) string {
	type hook struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
		Async   bool   `json:"async"`
	}
	type group struct {
		Hooks []hook `json:"hooks"`
	}
	h := hook{Type: "command", Command: "'" + strings.ReplaceAll(exe, "'", `'\''`) + "' claude-event", Timeout: 10, Async: true}
	hooks := map[string][]group{}
	for _, e := range claudeEvents {
		hooks[e] = []group{{Hooks: []hook{h}}}
	}
	b, _ := json.Marshal(map[string]any{"hooks": hooks})
	return string(b)
}

// savedClaude is the conversation to go on with after a restart.
type savedClaude struct {
	Session string `json:"session"`
	Dir     string `json:"dir"`
}

func claudeFile() string { return filepath.Join(paths.StateDir(), "claude.json") }

// lastConversation returns the conversation to resume in dir, or "".
func lastConversation(dir string) string {
	var s savedClaude
	b, err := os.ReadFile(claudeFile())
	if err != nil || json.Unmarshal(b, &s) != nil || s.Dir != dir {
		return ""
	}
	return s.Session
}

// saveConversation remembers the conversation ("" forgets it).
func saveConversation(session, dir string) {
	if session == "" {
		_ = os.Remove(claudeFile())
		return
	}
	if lastConversation(dir) == session || paths.EnsureDir(paths.StateDir()) != nil {
		return
	}
	b, _ := json.Marshal(savedClaude{Session: session, Dir: dir})
	tmp := claudeFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, claudeFile())
	}
}

// claudeEvent handles one hook.
func (a *App) claudeEvent(raw json.RawMessage) error {
	var e ClaudeEvent
	if err := json.Unmarshal(raw, &e); err != nil {
		return errors.New("invalid arguments")
	}
	cfg := a.store.Get().Claude
	k := &a.claude
	k.mu.Lock()
	if e.Terminal == "" || e.Terminal != k.id {
		k.mu.Unlock()
		return nil // a session that is being replaced
	}
	switch e.Event {
	case "SessionStart":
		// A conversation exists on disk only after its first message.
		if e.Source == "clear" {
			saveConversation("", "")
		} else if e.Source != "startup" {
			saveConversation(e.Session, k.dir)
		}
	case "UserPromptSubmit", "Stop":
		saveConversation(e.Session, k.dir)
	}
	if e.Event == "Stop" {
		k.answer = e.Answer
	}
	k.mu.Unlock()

	text := a.claudeNotice(e)
	if text == "" || cfg.NoNotify {
		return nil
	}
	if s := a.terms.Get(e.Terminal); s == nil || s.Watched() {
		return nil // the answer is on the phone's screen already
	}
	if n := a.Notifier(); n != nil {
		go func() {
			if err := n.SendPanel(text, "claude"); err != nil {
				a.log.Warn("claude notice not sent", "err", err)
			}
		}()
	}
	return nil
}

const claudeNoticeMax = 1500

// claudeNotice is the chat message for an event, "" for none.
func (a *App) claudeNotice(e ClaudeEvent) string {
	body := func(s string) string {
		s = strings.TrimSpace(s)
		if r := []rune(s); len(r) > claudeNoticeMax {
			s = strings.TrimSpace(string(r[:claudeNoticeMax])) + "…"
		}
		if s == "" {
			return ""
		}
		return "\n\n" + htmlEsc(s)
	}
	switch e.Event {
	case "Stop":
		return i18n.T(a.Lang(), "claude.done") + body(e.Answer)
	case "StopFailure":
		return i18n.T(a.Lang(), "claude.stopped") + body(e.Error)
	case "Notification":
		switch e.Type {
		case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			return i18n.T(a.Lang(), "claude.asks") + body(e.Message)
		}
	}
	return ""
}

// ClaudeAnswer implements core.Host.
func (a *App) ClaudeAnswer() string {
	a.claude.mu.Lock()
	defer a.claude.mu.Unlock()
	return a.claude.answer
}

// RestartClaude implements core.Host.
func (a *App) RestartClaude(source string, fresh bool) {
	k := &a.claude
	k.mu.Lock()
	id := k.id
	k.id = "" // what the old one still reports no longer counts
	if fresh {
		saveConversation("", "")
		k.answer = ""
	}
	k.mu.Unlock()
	detail := "continue"
	if fresh {
		detail = "new conversation"
	}
	a.auditLog.Add(audit.Entry{Source: source, Action: "claude.restart", Detail: detail, OK: true})
	if id != "" {
		a.terms.Kill(id)
	}
}
