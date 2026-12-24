package daemon

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"omaremote/internal/config"
	"omaremote/internal/core"
	"omaremote/internal/desktop"
	"omaremote/internal/i18n"
)

// Health implements core.Host: the things that decide whether the computer
// can be reached and used from afar.
func (a *App) Health(ctx context.Context) []core.Check {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	st := a.Status()
	var out []core.Check
	add := func(id, level, detail string) { out = append(out, core.Check{ID: id, Level: level, Detail: detail}) }
	pick := func(ok bool, bad string) string {
		if ok {
			return core.LevelOK
		}
		return bad
	}
	add("bot", pick(st.BotState == core.BotOnline, core.LevelError), strings.TrimSpace("@"+st.BotUsername+" "+st.BotError))
	if st.TunnelProv != config.TunnelNone {
		level := pick(st.TunnelState == core.TunnelReady, core.LevelError)
		if level == core.LevelOK && st.TunnelError != "" {
			level = core.LevelWarn // up, but the last check of it failed
		}
		detail := strings.TrimSpace(st.TunnelProv + " " + st.TunnelError)
		add("tunnel", level, strings.ReplaceAll(detail, a.store.Secrets().PathSecret, "…"))
	}
	add("pin", pick(st.PinSet || st.BiometricSet, core.LevelError), "")
	if c := a.Claude(); c.Enabled {
		add("claude", pick(c.Error == "", core.LevelWarn), strings.TrimSpace(c.Dir+" "+c.Error))
	}

	// Does it come back by itself after a restart?
	unit, _ := desktop.Output(ctx, 4*time.Second, "systemctl", "--user", "is-enabled", "omaremote.service")
	add("autostart", pick(st.Autostart && strings.TrimSpace(string(unit)) == "enabled", core.LevelWarn), "")
	if st.DiskEncrypted {
		add("encrypted", core.LevelWarn, "")
	}

	disk := core.LevelOK
	var full []string
	for _, d := range a.sys.Snapshot(ctx).Disks {
		if d.Percent >= 90 {
			disk = core.LevelWarn
			full = append(full, fmt.Sprintf("%s %.0f%%", d.Mount, d.Percent))
		}
	}
	add("disk", disk, strings.Join(full, ", "))

	failed := func(args ...string) (names []string) {
		b, err := desktop.Output(ctx, 4*time.Second, "systemctl", append(args, "list-units", "--state=failed", "--no-legend", "--plain")...)
		if err != nil {
			return nil
		}
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 3 && f[2] == "failed" {
				names = append(names, f[0])
			}
		}
		return names
	}
	units := append(failed(), failed("--user")...)
	add("units", pick(len(units) == 0, core.LevelWarn), strings.Join(units, ", "))

	var missing []string
	for _, t := range []string{"grim", "wtype", "wl-copy", "ydotool", "gpu-screen-recorder", "ffmpeg"} {
		if !desktop.Has(t) {
			missing = append(missing, t)
		}
	}
	add("tools", pick(len(missing) == 0, core.LevelWarn), strings.Join(missing, ", "))
	if r := a.store.Restored; len(r) > 0 {
		add("restored", core.LevelWarn, strings.Join(r, ", "))
	}
	return out
}

// reportRestored tells the owner that a settings file had been damaged.
func (a *App) reportRestored() {
	if r := a.store.Restored; len(r) > 0 {
		a.log.Warn("damaged settings were read from their copy", "files", r)
		a.tell(i18n.T(a.Lang(), "alert.restored", strings.Join(r, ", ")), "health")
	}
}

// watchdog tells systemd that the daemon is alive, as long as it really is: a
// daemon that hangs would stay unreachable, so systemd starts it again.
func (a *App) watchdog(ctx context.Context) {
	sock := os.Getenv("NOTIFY_SOCKET")
	usec, _ := strconv.Atoi(os.Getenv("WATCHDOG_USEC"))
	os.Unsetenv("NOTIFY_SOCKET") // not for the programs started from here
	os.Unsetenv("WATCHDOG_USEC")
	os.Unsetenv("WATCHDOG_PID")
	if sock == "" || usec <= 0 {
		return
	}
	if sock[0] == '@' {
		sock = "\x00" + sock[1:]
	}
	conn, err := net.Dial("unixgram", sock)
	if err != nil {
		a.log.Warn("watchdog is off", "err", err)
		return
	}
	go func() {
		defer conn.Close()
		t := time.NewTicker(time.Duration(usec) * time.Microsecond / 4)
		defer t.Stop()
		for {
			a.Status() // takes every lock that matters; blocks if one is stuck
			a.tasks.Count()
			_, _ = conn.Write([]byte("WATCHDOG=1"))
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}
