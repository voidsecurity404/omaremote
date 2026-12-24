package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"omaremote/internal/audit"
	"omaremote/internal/core"
	"omaremote/internal/i18n"
	"omaremote/internal/paths"
)

// Claude Code tells the daemon what it is doing through hooks: small commands
// it runs on certain events. They are given to the kept session only, on its
// command line, so the user's own settings and other sessions are untouched.
//
// Three things come from them: a message in the chat when Claude has finished
// or needs an answer while nobody is looking, the id of the conversation, so
// that it goes on after the computer or omaremote restarts, and which file is
// about to be edited, so that the change can be shown and taken back.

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
	Tool     struct {
		File     string `json:"file_path,omitempty"`
		Notebook string `json:"notebook_path,omitempty"`
	} `json:"tool_input"` // PreToolUse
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
		Matcher string `json:"matcher,omitempty"`
		Hooks   []hook `json:"hooks"`
	}
	h := hook{Type: "command", Command: "'" + strings.ReplaceAll(exe, "'", `'\''`) + "' claude-event", Timeout: 10, Async: true}
	hooks := map[string][]group{}
	for _, e := range claudeEvents {
		hooks[e] = []group{{Hooks: []hook{h}}}
	}
	// Claude waits for this one: the copy has to be made before the edit.
	h.Async = false
	hooks["PreToolUse"] = []group{{Matcher: "Edit|MultiEdit|Write|NotebookEdit", Hooks: []hook{h}}}
	b, _ := json.Marshal(map[string]any{"hooks": hooks})
	return string(b)
}

// savedClaude is the conversation to go on with in a folder.
type savedClaude struct {
	Session string `json:"session"`
	Dir     string `json:"dir"`
}

const maxClaudeDirs = 20

func claudeFile() string { return filepath.Join(paths.StateDir(), "claude.json") }

// conversations returns the saved ones, the latest first.
func conversations() []savedClaude {
	b, err := os.ReadFile(claudeFile())
	if err != nil {
		return nil
	}
	var list []savedClaude
	if json.Unmarshal(b, &list) == nil {
		return list
	}
	var one savedClaude // written by 0.2.0
	if json.Unmarshal(b, &one) == nil && one.Session != "" {
		return []savedClaude{one}
	}
	return nil
}

// lastConversation returns the conversation to resume in dir, or "".
func lastConversation(dir string) string {
	for _, c := range conversations() {
		if c.Dir == dir {
			return c.Session
		}
	}
	return ""
}

// saveConversation remembers dir's conversation ("" forgets it).
func saveConversation(session, dir string) {
	old := conversations()
	if len(old) > 0 && old[0].Dir == dir && old[0].Session == session {
		return
	}
	list := []savedClaude{}
	if session != "" {
		list = append(list, savedClaude{Session: session, Dir: dir})
	}
	for _, c := range old {
		if c.Dir != dir && len(list) < maxClaudeDirs {
			list = append(list, c)
		}
	}
	b, _ := json.Marshal(list)
	_ = paths.WriteFile(claudeFile(), b)
}

// ClaudeDirs implements core.Host: folders with a conversation, then the
// projects found in the usual places.
func (a *App) ClaudeDirs() []core.ClaudeDir {
	out := []core.ClaudeDir{}
	seen := map[string]bool{}
	add := func(p string, recent bool) {
		if st, err := os.Stat(p); err == nil && st.IsDir() && !seen[p] {
			seen[p] = true
			out = append(out, core.ClaudeDir{Path: p, Recent: recent})
		}
	}
	for _, c := range conversations() {
		add(c.Dir, true)
	}
	add(a.store.Get().Claude.WorkDir(), false)
	for _, d := range []string{"Work", "Projects", "projects", "Code", "code", "src", "dev"} {
		root := filepath.Join(paths.Home(), d)
		es, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		add(root, false)
		for _, e := range es {
			if len(out) < 100 && !strings.HasPrefix(e.Name(), ".") {
				add(filepath.Join(root, e.Name()), false)
			}
		}
	}
	return out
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
			saveConversation("", k.dir)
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

	if e.Event == "PreToolUse" {
		if p := e.Tool.File + e.Tool.Notebook; p != "" {
			if err := a.changes.Before(p); err != nil {
				a.log.Warn("cannot keep a file's old version", "err", err)
			}
		}
		return nil
	}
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
		saveConversation("", k.dir)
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
