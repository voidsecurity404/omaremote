// Package alerts watches the machine and pushes noteworthy events to the
// admin: going to sleep, waking up, shutting down, low battery, overheating,
// a full disk and (optionally) desktop notifications.
package alerts

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"

	"omaremote/internal/core"
	"omaremote/internal/desktop"
	"omaremote/internal/i18n"
	"omaremote/internal/sysinfo"
)

// Watcher runs all monitors until its context ends.
type Watcher struct {
	host core.Host
	log  *slog.Logger

	mu          sync.Mutex
	batteryLow  bool
	hotSince    time.Time
	lastTemp    time.Time
	diskAlerted map[string]time.Time
	lastNotify  []time.Time
	quietUntil  time.Time
}

// New creates a watcher.
func New(host core.Host, log *slog.Logger) *Watcher {
	return &Watcher{host: host, log: log, diskAlerted: map[string]time.Time{}}
}

func (w *Watcher) t(key string, args ...any) string {
	return i18n.T(w.host.Lang(), key, args...)
}

func (w *Watcher) send(text string) {
	if n := w.host.Notifier(); n != nil {
		if err := n.SendText(text); err != nil {
			w.log.Warn("alert not delivered", "err", err)
		}
	}
}

// Run blocks until ctx is cancelled.
func (w *Watcher) Run(ctx context.Context) {
	go w.watchLogind(ctx)
	go w.forwardNotifications(ctx)
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	// First check shortly after start, once the bot is up.
	first := time.NewTimer(20 * time.Second)
	defer first.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			w.check(ctx)
		case <-t.C:
			w.check(ctx)
		}
	}
}

func (w *Watcher) check(ctx context.Context) {
	cfg := w.host.Config().Alerts
	if !cfg.Battery && !cfg.Temperature && !cfg.Disk {
		return
	}
	snap := w.host.Sys().Snapshot(ctx)
	w.mu.Lock()
	defer w.mu.Unlock()
	if cfg.Battery && snap.Battery != nil {
		b := snap.Battery
		low := b.Percent <= cfg.BatteryThreshold && !b.Plugged
		if low && !w.batteryLow {
			go w.send(w.t("alert.battery", b.Percent))
		}
		// Hysteresis: re-arm only after charging or climbing well above.
		if !low && (b.Plugged || b.Percent > cfg.BatteryThreshold+5) {
			w.batteryLow = false
		} else if low {
			w.batteryLow = true
		}
	}
	if cfg.Temperature {
		if t, ok := sysinfo.MaxTemp(snap.Temps); ok && t.Celsius >= cfg.TemperatureThreshold {
			if w.hotSince.IsZero() {
				w.hotSince = time.Now()
			}
			// Sustained for two checks, at most every 30 minutes.
			if time.Since(w.hotSince) >= 55*time.Second && time.Since(w.lastTemp) > 30*time.Minute {
				w.lastTemp = time.Now()
				go w.send(w.t("alert.temp", esc(trim(t.Label, 60)), fmt.Sprintf("%.0f", t.Celsius)))
			}
		} else {
			w.hotSince = time.Time{}
		}
	}
	if cfg.Disk {
		for _, d := range snap.Disks {
			if d.Percent >= float64(cfg.DiskThreshold) {
				if time.Since(w.diskAlerted[d.Mount]) > 12*time.Hour {
					w.diskAlerted[d.Mount] = time.Now()
					go w.send(w.t("alert.disk", esc(trim(d.Mount, 200)), fmt.Sprintf("%.0f", d.Percent)))
				}
			}
		}
	}
}

// watchLogind announces sleep, wake and shutdown. A logind "delay" inhibitor
// lock gives the farewell message a few seconds to leave before the machine
// actually sleeps or powers off.
func (w *Watcher) watchLogind(ctx context.Context) {
	for ctx.Err() == nil {
		if err := w.logindLoop(ctx); err != nil && ctx.Err() == nil {
			w.log.Warn("logind watcher", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func (w *Watcher) logindLoop(ctx context.Context) error {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.login1.Manager"), dbus.WithMatchObjectPath("/org/freedesktop/login1")); err != nil {
		return err
	}
	sigs := make(chan *dbus.Signal, 16)
	conn.Signal(sigs)
	defer conn.RemoveSignal(sigs)

	inhibit := func() *os.File {
		var fd dbus.UnixFD
		err := conn.Object("org.freedesktop.login1", "/org/freedesktop/login1").Call(
			"org.freedesktop.login1.Manager.Inhibit", 0, "sleep:shutdown", "Omaremote", "Tell the phone the computer is going offline", "delay").Store(&fd)
		if err != nil {
			return nil
		}
		return os.NewFile(uintptr(fd), "omaremote-inhibit")
	}
	lock := inhibit()
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	host, _ := os.Hostname()
	for {
		select {
		case <-ctx.Done():
			return nil
		case s, ok := <-sigs:
			if !ok {
				return fmt.Errorf("system bus closed")
			}
			if len(s.Body) != 1 {
				continue
			}
			starting, _ := s.Body[0].(bool)
			alerts := w.host.Config().Alerts.Power
			switch s.Name {
			case "org.freedesktop.login1.Manager.PrepareForSleep":
				if starting {
					if alerts {
						w.sendWithin(w.t("alert.sleep", esc(host)), 3*time.Second)
					}
					if lock != nil {
						lock.Close()
						lock = nil
					}
				} else {
					lock = inhibit()
					if alerts {
						// The network needs a moment after resume.
						go w.sendRetry(ctx, w.t("alert.wake", esc(host)), 8*time.Second)
					}
				}
			case "org.freedesktop.login1.Manager.PrepareForShutdown":
				if starting {
					if alerts {
						w.sendWithin(w.t("alert.shutdown", esc(host)), 3*time.Second)
					}
					if lock != nil {
						lock.Close()
						lock = nil
					}
				} else {
					lock = inhibit()
				}
			}
		}
	}
}

// sendRetry sends text after wait, retrying for a few minutes: after a
// resume the network (Wi-Fi, DNS) often comes back later than the machine.
func (w *Watcher) sendRetry(ctx context.Context, text string, wait time.Duration) {
	delay := wait
	for attempt := 0; attempt < 8; attempt++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		n := w.host.Notifier()
		if n == nil {
			delay = 15 * time.Second
			continue
		}
		err := n.SendText(text)
		if err == nil {
			return
		}
		w.log.Warn("alert not delivered yet; retrying", "err", err)
		delay = min(delay*2, time.Minute)
	}
}

func (w *Watcher) sendWithin(text string, d time.Duration) {
	done := make(chan struct{})
	go func() { w.send(text); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// forwardNotifications eavesdrops on org.freedesktop.Notifications.Notify
// calls on the session bus and relays them when the option is on.
func (w *Watcher) forwardNotifications(ctx context.Context) {
	for ctx.Err() == nil {
		if w.host.Config().Alerts.ForwardNotifications {
			if err := w.notifyLoop(ctx); err != nil && ctx.Err() == nil {
				w.log.Warn("notification forwarder", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

func (w *Watcher) notifyLoop(ctx context.Context) error {
	addr := desktop.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if addr == "" {
		return fmt.Errorf("no session bus")
	}
	conn, err := dbus.Dial(addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Auth(nil); err != nil {
		return err
	}
	if err := conn.Hello(); err != nil {
		return err
	}
	rule := "type='method_call',interface='org.freedesktop.Notifications',member='Notify'"
	if err := conn.BusObject().Call("org.freedesktop.DBus.Monitoring.BecomeMonitor", 0, []string{rule}, uint32(0)).Err; err != nil {
		return err
	}
	msgs := make(chan *dbus.Message, 32)
	conn.Eavesdrop(msgs)
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-msgs:
			if !ok {
				return fmt.Errorf("session bus closed")
			}
			if !w.host.Config().Alerts.ForwardNotifications {
				return nil
			}
			if m.Type != dbus.TypeMethodCall || len(m.Body) < 5 {
				continue
			}
			app, _ := m.Body[0].(string)
			summary, _ := m.Body[3].(string)
			body, _ := m.Body[4].(string)
			if app == "Omaremote" || app == "notify-send" && strings.HasPrefix(summary, "Omaremote") {
				continue
			}
			if !w.allowNotification() {
				continue
			}
			go w.send(w.t("alert.notification", esc(trim(app, 60)), esc(trim(summary, 200)), esc(trim(stripTags(body), 600))))
		}
	}
}

// allowNotification rate-limits forwarding to 15 per minute.
func (w *Watcher) allowNotification() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	if now.Before(w.quietUntil) {
		return false
	}
	kept := w.lastNotify[:0]
	for _, t := range w.lastNotify {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	w.lastNotify = append(kept, now)
	if len(w.lastNotify) > 15 {
		w.quietUntil = now.Add(5 * time.Minute)
		return false
	}
	return true
}

// trim keeps at most n bytes without cutting a character in half: Telegram
// refuses text that is not valid UTF-8 (any Cyrillic text cut mid-letter).
func trim(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

func esc(s string) string { return html.EscapeString(s) }

func stripTags(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}
