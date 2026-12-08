package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"omaremote/internal/desktop"
	"omaremote/internal/hypr"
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
	c := inputCaps{Keyboard: desktop.Has("wtype"), Pointer: hypr.Available(), Click: desktop.Has("ydotool") || desktop.Has("dotool")}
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
		fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var err error
	switch req.Type {
	case "text":
		if req.Text == "" || len(req.Text) > 4000 {
			err = errors.New("text must be 1–4000 characters")
			break
		}
		_, err = desktop.Output(ctx, 10*time.Second, "wtype", "--", req.Text)
	case "key":
		var args []string
		if args, err = wtypeArgs(req.Combo); err == nil {
			_, err = desktop.Output(ctx, 5*time.Second, "wtype", args...)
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
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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
		return errors.New("no monitor")
	}
	scale := m.Scale
	if scale <= 0 {
		scale = 1
	}
	lx := m.X + int(x*float64(m.Width)/scale)
	ly := m.Y + int(y*float64(m.Height)/scale)
	return hypr.Dispatch(ctx, "movecursor", fmt.Sprintf("%d %d", lx, ly))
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
	if desktop.Has("ydotool") {
		_, err := desktop.Output(ctx, 5*time.Second, "ydotool", "click", code)
		return err
	}
	if desktop.Has("dotool") {
		_, err := desktop.OutputStdin(ctx, 5*time.Second, []byte("click "+button+"\n"), "dotool")
		return err
	}
	return errors.New("clicking needs ydotool or dotool")
}
