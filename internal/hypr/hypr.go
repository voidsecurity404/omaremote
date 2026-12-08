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

// Dispatch runs a Hyprland dispatcher and reports its error text.
func Dispatch(ctx context.Context, dispatcher string, args string) error {
	if !dispatcherRe.MatchString(dispatcher) {
		return fmt.Errorf("invalid dispatcher %q", dispatcher)
	}
	if strings.ContainsAny(args, "\n\r") {
		return errors.New("invalid dispatcher argument")
	}
	b, err := Request(ctx, strings.TrimSpace("dispatch "+dispatcher+" "+args))
	if err != nil {
		return err
	}
	if s := strings.TrimSpace(string(b)); s != "ok" && s != "" {
		return errors.New(s)
	}
	return nil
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
	return Dispatch(ctx, "focuswindow", "address:"+address)
}

// CloseWindow asks a window to close.
func CloseWindow(ctx context.Context, address string) error {
	if !addressRe.MatchString(address) {
		return errors.New("invalid window address")
	}
	return Dispatch(ctx, "closewindow", "address:"+address)
}

// KillWindow forcibly kills a window's client.
func KillWindow(ctx context.Context, address string) error {
	if !addressRe.MatchString(address) {
		return errors.New("invalid window address")
	}
	return Dispatch(ctx, "killwindow", "address:"+address)
}

// SwitchWorkspace changes to workspace n (1..99).
func SwitchWorkspace(ctx context.Context, n int) error {
	if n < 1 || n > 99 {
		return errors.New("workspace must be between 1 and 99")
	}
	return Dispatch(ctx, "workspace", fmt.Sprint(n))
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
	return Dispatch(ctx, "exec", command)
}

// Available reports whether Hyprland can be reached.
func Available() bool { return desktop.HyprlandSignature() != "" }
