// Package hypr talks to Hyprland over its IPC socket directly, without
// spawning hyprctl for every request.
package hypr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"omaremote/internal/desktop"
)

// ErrNoHyprland means no running Hyprland instance was found.
var ErrNoHyprland = errors.New("hyprland is not running")

func socketPath() (string, error) {
	sig := desktop.HyprlandSignature()
	if sig == "" {
		return "", ErrNoHyprland
	}
	return filepath.Join(desktop.RuntimeDir(), "hypr", sig, ".socket.sock"), nil
}

// Request sends a raw IPC request ("j/clients", "dispatch workspace 2").
func Request(ctx context.Context, req string) ([]byte, error) {
	path, err := socketPath()
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("hyprland ipc: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := conn.Write([]byte(req)); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(conn, 8<<20))
}

func getJSON(ctx context.Context, what string, v any) error {
	b, err := Request(ctx, "j/"+what)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Dispatch runs a Hyprland dispatcher in the classic syntax
// ("movecursor 10 20") and reports its error text. Hyprland 0.57 and later
// read dispatch requests as Lua instead; the helpers below speak both.
func Dispatch(ctx context.Context, dispatcher string, args string) error {
	if !dispatcherRe.MatchString(dispatcher) {
		return fmt.Errorf("invalid dispatcher %q", dispatcher)
	}
	if strings.ContainsAny(args, "\n\r") {
		return errors.New("invalid dispatcher argument")
	}
	return send(ctx, strings.TrimSpace("dispatch "+dispatcher+" "+args))
}

func send(ctx context.Context, req string) error {
	b, err := Request(ctx, req)
	if err != nil {
		return err
	}
	if s := strings.TrimSpace(string(b)); s != "ok" && s != "" {
		return errors.New(s)
	}
	return nil
}

// Dispatch syntax of the running Hyprland, learned on first use.
const (
	syntaxUnknown int32 = iota
	syntaxClassic
	syntaxLua
)

var syntax atomic.Int32

// isLuaRefusal reports whether Hyprland read a classic dispatch as Lua and
// could not parse it: `[string "return hl.dispatch(movecursor 1 2)"]:1:
// ')' expected near '1'`. Such a request never runs anything.
func isLuaRefusal(err error) bool {
	if err == nil {
		return false
	}
	m := err.Error()
	return strings.Contains(m, "hl.dispatch") || strings.Contains(m, "hl.dsp")
}

// dispatch runs one action: classic is the old "name args" form, lua the
// hl.dsp expression for Hyprland 0.57+. The syntax that works is
// remembered, so later calls go straight to it.
func dispatch(ctx context.Context, classicName, classicArgs, lua string) error {
	if syntax.Load() == syntaxLua {
		return send(ctx, "dispatch "+lua)
	}
	err := Dispatch(ctx, classicName, classicArgs)
	if isLuaRefusal(err) {
		syntax.Store(syntaxLua)
		return send(ctx, "dispatch "+lua)
	}
	if err == nil {
		syntax.Store(syntaxClassic)
	}
	return err
}

// luaString quotes s as a Lua string literal.
func luaString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' || c == '"':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, "\\%03d", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// MoveCursor puts the pointer at layout coordinates x, y.
func MoveCursor(ctx context.Context, x, y int) error {
	return dispatch(ctx, "movecursor", fmt.Sprintf("%d %d", x, y),
		fmt.Sprintf("hl.dsp.cursor.move({ x = %d, y = %d })", x, y))
}

var (
	dispatcherRe = regexp.MustCompile(`^[a-z]+$`)
	addressRe    = regexp.MustCompile(`^0x[0-9a-f]{1,16}$`)
)

// Workspace is a Hyprland workspace reference.
type Workspace struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Client is a window.
type Client struct {
	Address        string    `json:"address"`
	Mapped         bool      `json:"mapped"`
	Hidden         bool      `json:"hidden"`
	At             [2]int    `json:"at"`
	Size           [2]int    `json:"size"`
	Workspace      Workspace `json:"workspace"`
	Floating       bool      `json:"floating"`
	Monitor        int       `json:"monitor"`
	Class          string    `json:"class"`
	Title          string    `json:"title"`
	PID            int       `json:"pid"`
	Fullscreen     any       `json:"fullscreen"`
	FocusHistoryID int       `json:"focusHistoryID"`
}

// Monitor is an output.
type Monitor struct {
	ID              int       `json:"id"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	Width           int       `json:"width"`
	Height          int       `json:"height"`
	RefreshRate     float64   `json:"refreshRate"`
	X               int       `json:"x"`
	Y               int       `json:"y"`
	Scale           float64   `json:"scale"`
	Focused         bool      `json:"focused"`
	DPMSStatus      bool      `json:"dpmsStatus"`
	ActiveWorkspace Workspace `json:"activeWorkspace"`
	Disabled        bool      `json:"disabled"`
	Transform       int       `json:"transform"`
}

// WorkspaceInfo is a workspace with its window count.
type WorkspaceInfo struct {
	ID              int    `json:"id"`
	Name            string `json:"name"`
	Monitor         string `json:"monitor"`
	Windows         int    `json:"windows"`
	LastWindowTitle string `json:"lastwindowtitle"`
}

// Clients lists mapped windows, most recently focused first.
func Clients(ctx context.Context) ([]Client, error) {
	var cs []Client
	if err := getJSON(ctx, "clients", &cs); err != nil {
		return nil, err
	}
	out := cs[:0]
	for _, c := range cs {
		if c.Mapped && c.Workspace.ID > 0 {
			out = append(out, c)
		}
	}
	sortByFocus(out)
	return out, nil
}

func sortByFocus(cs []Client) {
	for i := 1; i < len(cs); i++ {
		for j := i; j > 0 && cs[j].FocusHistoryID < cs[j-1].FocusHistoryID; j-- {
			cs[j], cs[j-1] = cs[j-1], cs[j]
		}
	}
}

// Monitors lists enabled outputs.
func Monitors(ctx context.Context) ([]Monitor, error) {
	var ms []Monitor
	if err := getJSON(ctx, "monitors", &ms); err != nil {
		return nil, err
	}
	out := ms[:0]
	for _, m := range ms {
		if !m.Disabled {
			out = append(out, m)
		}
	}
	return out, nil
}

// Workspaces lists workspaces.
func Workspaces(ctx context.Context) ([]WorkspaceInfo, error) {
	var ws []WorkspaceInfo
	if err := getJSON(ctx, "workspaces", &ws); err != nil {
		return nil, err
	}
	out := ws[:0]
	for _, w := range ws {
		if w.ID > 0 {
			out = append(out, w)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].ID < out[j-1].ID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, nil
}

// ActiveWindow returns the focused window, or nil when none is.
func ActiveWindow(ctx context.Context) (*Client, error) {
	var c Client
	if err := getJSON(ctx, "activewindow", &c); err != nil {
		return nil, err
	}
	if c.Address == "" {
		return nil, nil
	}
	return &c, nil
}

// FocusWindow focuses a window by address.
func FocusWindow(ctx context.Context, address string) error {
	if !addressRe.MatchString(address) {
		return errors.New("invalid window address")
	}
	return dispatch(ctx, "focuswindow", "address:"+address,
		"hl.dsp.focus({ window = "+luaString("address:"+address)+" })")
}

// CloseWindow asks a window to close.
func CloseWindow(ctx context.Context, address string) error {
	if !addressRe.MatchString(address) {
		return errors.New("invalid window address")
	}
	return dispatch(ctx, "closewindow", "address:"+address,
		"hl.dsp.window.close({ window = "+luaString("address:"+address)+" })")
}

// KillWindow forcibly kills a window's client.
func KillWindow(ctx context.Context, address string) error {
	if !addressRe.MatchString(address) {
		return errors.New("invalid window address")
	}
	return dispatch(ctx, "killwindow", "address:"+address,
		"hl.dsp.window.kill({ window = "+luaString("address:"+address)+" })")
}

// SwitchWorkspace changes to workspace n (1..99).
func SwitchWorkspace(ctx context.Context, n int) error {
	if n < 1 || n > 99 {
		return errors.New("workspace must be between 1 and 99")
	}
	return dispatch(ctx, "workspace", fmt.Sprint(n),
		"hl.dsp.focus({ workspace = "+luaString(fmt.Sprint(n))+" })")
}

// Exec launches a program through Hyprland (inherits the session cleanly).
func Exec(ctx context.Context, command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return errors.New("empty command")
	}
	if desktop.Has("uwsm-app") {
		command = "uwsm-app -- " + command
	}
	if strings.ContainsAny(command, "\n\r") {
		return errors.New("invalid command")
	}
	return dispatch(ctx, "exec", command, "hl.dsp.exec_cmd("+luaString(command)+")")
}

// Available reports whether Hyprland can be reached.
func Available() bool { return desktop.HyprlandSignature() != "" }

// LayoutSize is the monitor's size in layout coordinates: scaled, and
// with width and height swapped when it is rotated by 90 or 270 degrees.
func (m Monitor) LayoutSize() (w, h float64) {
	scale := m.Scale
	if scale <= 0 {
		scale = 1
	}
	w, h = float64(m.Width)/scale, float64(m.Height)/scale
	if m.Transform%2 == 1 {
		w, h = h, w
	}
	return w, h
}
