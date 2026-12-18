package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"omaremote/internal/desktop"
	"omaremote/internal/hypr"
	"omaremote/internal/i18n"
)

// Remote input: keyboard through wtype (virtual-keyboard protocol), pointer
// moves through Hyprland, clicks through ydotool or dotool when installed.

type inputCaps struct {
	Keyboard bool   `json:"keyboard"`
	Pointer  bool   `json:"pointer"`
	Click    bool   `json:"click"`
	Hint     string `json:"hint,omitempty"`
}

func caps() inputCaps {
	c := inputCaps{Keyboard: desktop.Has("wtype"), Pointer: hypr.Available(), Click: desktop.Has("dotool") || (desktop.Has("ydotool") && (ydotoolSocket() != "" || ydotoolUnit()))}
	if !c.Click {
		c.Hint = "install ydotool (and enable ydotool.service) to click remotely"
	}
	return c
}

func (s *Server) handleInputCaps(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, caps())
}

var keyRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,24}$`)

var modNames = map[string]string{"ctrl": "ctrl", "control": "ctrl", "shift": "shift", "alt": "alt", "super": "logo", "win": "logo", "logo": "logo", "meta": "logo", "altgr": "altgr"}

// wtypeArgs turns "ctrl+shift+t" into wtype arguments.
func wtypeArgs(combo string) ([]string, error) {
	parts := strings.Split(strings.TrimSpace(combo), "+")
	if len(parts) == 0 || len(parts) > 5 {
		return nil, errors.New("invalid key combination")
	}
	key := parts[len(parts)-1]
	if !keyRe.MatchString(key) {
		return nil, errors.New("invalid key")
	}
	var mods []string
	for _, p := range parts[:len(parts)-1] {
		m, ok := modNames[strings.ToLower(p)]
		if !ok {
			return nil, fmt.Errorf("unknown modifier %q", p)
		}
		mods = append(mods, m)
	}
	var args []string
	for _, m := range mods {
		args = append(args, "-M", m)
	}
	if len(key) == 1 && len(mods) > 0 {
		key = strings.ToLower(key)
	}
	args = append(args, "-k", key)
	for i := len(mods) - 1; i >= 0; i-- {
		args = append(args, "-m", mods[i])
	}
	return args, nil
}

func (s *Server) handleInput(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Type   string  `json:"type"`
		Text   string  `json:"text"`
		Combo  string  `json:"combo"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Output string  `json:"output"`
		Button string  `json:"button"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	var err error
	target := ""
	switch req.Type {
	case "text":
		if req.Text == "" || len(req.Text) > 4000 {
			err = i18n.Err("err.text_length")
			break
		}
		if target, err = keyboardTarget(ctx); err == nil {
			err = typeText(ctx, req.Text)
		}
	case "key":
		var args []string
		if args, err = wtypeArgs(req.Combo); err == nil {
			if target, err = keyboardTarget(ctx); err == nil {
				err = runWtype(ctx, 5*time.Second, nil, append(append([]string{"-s", "40"}, args...), "-s", "120")...)
			}
		}
	case "move", "click":
		if req.Type == "move" || req.Output != "" {
			err = moveCursor(ctx, req.Output, req.X, req.Y)
		}
		if err == nil && req.Type == "click" {
			err = click(ctx, req.Button)
		}
	default:
		err = errors.New("unknown input type")
	}
	detail := req.Type
	if req.Type == "key" {
		detail += " " + req.Combo
	}
	s.audit("input", detail, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "window": target})
}

// keyboardTarget names the window that will receive typed keys. Keys sent
// with no focused window go nowhere while wtype still reports success, so
// that is an error here.
func keyboardTarget(ctx context.Context) (string, error) {
	if !hypr.Available() {
		return "", nil
	}
	w, err := hypr.ActiveWindow(ctx)
	if err != nil {
		return "", nil // can't tell; type anyway
	}
	if w == nil {
		return "", i18n.Err("err.no_focus")
	}
	name := strings.TrimSpace(w.Title)
	if name == "" {
		name = w.Class
	}
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60]) + "…"
	}
	return name, nil
}

// typeText types text into the focused window. The text goes through
// stdin, so text starting with "-" is never read as an option. wtype waits
// a moment before typing (the window first gets wtype's keymap) and after
// it (Hyprland drops the last keys of a virtual keyboard that leaves at
// once).
func typeText(ctx context.Context, text string) error {
	delay := "2"
	if len([]rune(text)) > 1500 {
		delay = "0"
	}
	return runWtype(ctx, 35*time.Second, []byte(text), "-s", "40", "-d", delay, "-", "-s", "120")
}

// runWtype runs wtype under a UTF-8 locale: in the C locale it cannot
// read any non-ASCII text ("Failed to deencode input argv").
func runWtype(ctx context.Context, timeout time.Duration, stdin []byte, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := desktop.Command(ctx, "wtype", args...)
	cmd.Env = withUTF8Locale(cmd.Env)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("wtype: %s", msg)
		}
		return fmt.Errorf("wtype: %w", err)
	}
	return nil
}

// withUTF8Locale sets LC_ALL=C.UTF-8; wtype only needs the character set.
func withUTF8Locale(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "LC_ALL=") {
			out = append(out, kv)
		}
	}
	return append(out, "LC_ALL=C.UTF-8")
}

// moveCursor puts the pointer at (x, y), given as 0..1 fractions of a
// monitor's area (the focused monitor when output is empty).
func moveCursor(ctx context.Context, output string, x, y float64) error {
	if x < 0 || x > 1 || y < 0 || y > 1 {
		return errors.New("coordinates must be between 0 and 1")
	}
	ms, err := hypr.Monitors(ctx)
	if err != nil {
		return err
	}
	var m *hypr.Monitor
	for i := range ms {
		if (output == "" && ms[i].Focused) || ms[i].Name == output {
			m = &ms[i]
		}
	}
	if m == nil && len(ms) > 0 {
		m = &ms[0]
	}
	if m == nil {
		return i18n.Err("err.no_monitor")
	}
	w, h := m.LayoutSize()
	lx := m.X + int(x*w)
	ly := m.Y + int(y*h)
	return hypr.MoveCursor(ctx, lx, ly)
}

func click(ctx context.Context, button string) error {
	if button == "" {
		button = "left"
	}
	codes := map[string]string{"left": "0xC0", "right": "0xC1", "middle": "0xC2"}
	code, ok := codes[button]
	if !ok {
		return errors.New("unknown button")
	}
	if desktop.Has("ydotool") && (ydotoolSocket() != "" || startYdotool(ctx)) {
		_, err := desktop.Output(ctx, 5*time.Second, "ydotool", "click", code)
		return err
	}
	if desktop.Has("dotool") {
		_, err := desktop.OutputStdin(ctx, 5*time.Second, []byte("click "+button+"\n"), "dotool")
		return err
	}
	return i18n.Err("err.click_tool")
}

// ydotool only talks to its daemon, ydotoold, through a socket; without it
// every click fails with "failed to connect socket".
func ydotoolSocket() string {
	cands := []string{desktop.Getenv("YDOTOOL_SOCKET"), filepath.Join(desktop.RuntimeDir(), ".ydotool_socket"), "/tmp/.ydotool_socket"}
	for _, p := range cands {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	return ""
}

// ydotoolUnit reports whether the ydotool package's user service exists.
func ydotoolUnit() bool {
	for _, dir := range []string{"/usr/lib/systemd/user", "/etc/systemd/user", filepath.Join(os.Getenv("HOME"), ".config/systemd/user")} {
		if _, err := os.Stat(filepath.Join(dir, "ydotool.service")); err == nil {
			return true
		}
	}
	return false
}

// startYdotool starts the ydotool user service for the session and waits
// for its socket.
func startYdotool(ctx context.Context) bool {
	if !ydotoolUnit() {
		return false
	}
	if _, err := desktop.Output(ctx, 5*time.Second, "systemctl", "--user", "start", "ydotool.service"); err != nil {
		return false
	}
	for i := 0; i < 30; i++ {
		if ydotoolSocket() != "" {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return false
}
