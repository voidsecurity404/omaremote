// Package power shuts down, reboots, suspends, locks and logs out, now or
// after a delay that can be cancelled.
package power

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"omaremote/internal/desktop"
)

// Action names.
const (
	Shutdown  = "shutdown"
	Reboot    = "reboot"
	Suspend   = "suspend"
	Hibernate = "hibernate"
	Lock      = "lock"
	Logout    = "logout"
)

// Valid reports whether a is a known action.
func Valid(a string) bool {
	switch a {
	case Shutdown, Reboot, Suspend, Hibernate, Lock, Logout:
		return true
	}
	return false
}

// Destructive actions end the session or the machine's uptime.
func Destructive(a string) bool { return a == Shutdown || a == Reboot || a == Logout }

// Pending describes a scheduled action.
type Pending struct {
	Action string    `json:"action"`
	At     time.Time `json:"at"`
}

// Controller runs power actions. Its zero value is not usable; use New.
type Controller struct {
	mu      sync.Mutex
	timer   *time.Timer
	pending *Pending
	// Before is called right before an action runs (to send a farewell message).
	Before func(action string)
	// OnChange is called whenever the schedule changes.
	OnChange func(*Pending)
	// OnScheduled is called with the outcome of a scheduled action.
	OnScheduled func(action string, err error)
	run         func(ctx context.Context, action string) error
}

// New creates a controller.
func New() *Controller { return &Controller{run: execute} }

// Run performs an action immediately.
func (c *Controller) Run(ctx context.Context, action string) error {
	if !Valid(action) {
		return fmt.Errorf("unknown power action %q", action)
	}
	if c.Before != nil && action != Lock {
		c.Before(action)
	}
	return c.run(ctx, action)
}

// Schedule runs action after delay, replacing any pending action.
func (c *Controller) Schedule(action string, delay time.Duration) (*Pending, error) {
	if !Valid(action) {
		return nil, fmt.Errorf("unknown power action %q", action)
	}
	if delay < time.Second || delay > 7*24*time.Hour {
		return nil, errors.New("delay must be between 1 second and 7 days")
	}
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
	}
	p := &Pending{Action: action, At: time.Now().Add(delay).Truncate(time.Second)}
	c.pending = p
	c.timer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		if c.pending != p {
			c.mu.Unlock()
			return
		}
		c.pending, c.timer = nil, nil
		c.mu.Unlock()
		c.changed(nil)
		err := c.Run(context.Background(), action)
		if c.OnScheduled != nil {
			c.OnScheduled(action, err)
		}
	})
	c.mu.Unlock()
	c.changed(p)
	return p, nil
}

// Cancel drops the pending action. It reports whether there was one.
func (c *Controller) Cancel() bool {
	c.mu.Lock()
	had := c.pending != nil
	if c.timer != nil {
		c.timer.Stop()
	}
	c.pending, c.timer = nil, nil
	c.mu.Unlock()
	if had {
		c.changed(nil)
	}
	return had
}

// Pending returns the scheduled action, if any.
func (c *Controller) Pending() *Pending {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		return nil
	}
	p := *c.pending
	return &p
}

func (c *Controller) changed(p *Pending) {
	if c.OnChange != nil {
		c.OnChange(p)
	}
}

func execute(ctx context.Context, action string) error {
	switch action {
	case Lock:
		if desktop.Has("omarchy-system-lock") {
			_, err := desktop.Output(ctx, 15*time.Second, "omarchy-system-lock")
			return err
		}
		_, err := desktop.Output(ctx, 10*time.Second, "loginctl", "lock-session")
		return err
	case Logout:
		if desktop.Has("uwsm") {
			return desktop.Start("uwsm", "stop")
		}
		_, err := desktop.Output(ctx, 10*time.Second, "loginctl", "terminate-session", os.Getenv("XDG_SESSION_ID"))
		return err
	}
	method := map[string]string{Shutdown: "PowerOff", Reboot: "Reboot", Suspend: "Suspend", Hibernate: "Hibernate"}[action]
	errLogind := logind(method)
	if errLogind == nil {
		return nil
	}
	// Fall back to systemctl, which asks polkit the same question but works
	// where the system bus is unreachable from this process.
	arg := map[string]string{Shutdown: "poweroff", Reboot: "reboot", Suspend: "suspend", Hibernate: "hibernate"}[action]
	if _, err := desktop.Output(ctx, 15*time.Second, "systemctl", arg, "--no-wall"); err != nil {
		return fmt.Errorf("%v; %v", errLogind, err)
	}
	return nil
}

func logind(method string) error {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	obj := conn.Object("org.freedesktop.login1", "/org/freedesktop/login1")
	call := obj.Call("org.freedesktop.login1.Manager."+method, 0, false)
	return call.Err
}

// CanHibernate asks logind whether hibernation is possible.
func CanHibernate() bool {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return false
	}
	defer conn.Close()
	var res string
	err = conn.Object("org.freedesktop.login1", "/org/freedesktop/login1").
		Call("org.freedesktop.login1.Manager.CanHibernate", 0).Store(&res)
	return err == nil && (res == "yes" || res == "challenge")
}

// DiskEncrypted reports whether the root filesystem sits on dm-crypt, in which
// case a reboot waits for the disk password and the computer will not come
// back online on its own.
func DiskEncrypted() bool {
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "dm-") {
			continue
		}
		uuid, err := os.ReadFile("/sys/block/" + e.Name() + "/dm/uuid")
		if err == nil && strings.HasPrefix(string(uuid), "CRYPT-") {
			return true
		}
	}
	return false
}

// ParseDelay accepts "90", "90s", "15m", "2h", "1h30m".
func ParseDelay(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" || s == "0" || s == "now" {
		return 0, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return d, nil
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err == nil && n >= 0 && fmt.Sprint(n) == s {
		return time.Duration(n) * time.Minute, nil
	}
	return 0, fmt.Errorf("invalid delay %q (examples: 10m, 1h, 90s)", s)
}
