// Package media controls volume (PipeWire via wpctl), screen brightness
// (brightnessctl) and media players (MPRIS over D-Bus).
package media

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"omaremote/internal/desktop"
)

// Volume is the default sink's level.
type Volume struct {
	Available bool `json:"available"`
	Percent   int  `json:"percent"`
	Muted     bool `json:"muted"`
}

// GetVolume reads the default output volume.
func GetVolume(ctx context.Context) Volume {
	b, err := desktop.Output(ctx, 3*time.Second, "wpctl", "get-volume", "@DEFAULT_AUDIO_SINK@")
	if err != nil {
		return Volume{}
	}
	return parseVolume(string(b))
}

func parseVolume(s string) Volume {
	// "Volume: 0.45" or "Volume: 0.45 [MUTED]"
	f := strings.Fields(s)
	if len(f) < 2 {
		return Volume{}
	}
	v, err := strconv.ParseFloat(f[1], 64)
	if err != nil {
		return Volume{}
	}
	return Volume{Available: true, Percent: int(math.Round(v * 100)), Muted: strings.Contains(s, "[MUTED]")}
}

// SetVolume sets the volume in percent (0..150).
func SetVolume(ctx context.Context, pct int) error {
	if pct < 0 {
		pct = 0
	}
	if pct > 150 {
		pct = 150
	}
	_, err := desktop.Output(ctx, 3*time.Second, "wpctl", "set-volume", "-l", "1.5", "@DEFAULT_AUDIO_SINK@", fmt.Sprintf("%d%%", pct))
	return err
}

// StepVolume changes the volume by delta percent.
func StepVolume(ctx context.Context, delta int) error {
	v := GetVolume(ctx)
	if !v.Available {
		return errors.New("no audio output")
	}
	return SetVolume(ctx, v.Percent+delta)
}

// SetMute sets (or toggles, when toggle is true) mute.
func SetMute(ctx context.Context, mute, toggle bool) error {
	arg := "0"
	if toggle {
		arg = "toggle"
	} else if mute {
		arg = "1"
	}
	_, err := desktop.Output(ctx, 3*time.Second, "wpctl", "set-mute", "@DEFAULT_AUDIO_SINK@", arg)
	return err
}

// Brightness of the first backlight.
type Brightness struct {
	Available bool   `json:"available"`
	Percent   int    `json:"percent"`
	Device    string `json:"device,omitempty"`
}

// GetBrightness reads the backlight level.
func GetBrightness(ctx context.Context) Brightness {
	if !desktop.Has("brightnessctl") {
		return Brightness{}
	}
	b, err := desktop.Output(ctx, 3*time.Second, "brightnessctl", "-m", "-c", "backlight")
	if err != nil {
		return Brightness{}
	}
	// intel_backlight,backlight,120,50%,240
	f := strings.Split(strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]), ",")
	if len(f) < 4 {
		return Brightness{}
	}
	p, err := strconv.Atoi(strings.TrimSuffix(f[3], "%"))
	if err != nil {
		return Brightness{}
	}
	return Brightness{Available: true, Percent: p, Device: f[0]}
}

// SetBrightness sets the backlight level (1..100).
func SetBrightness(ctx context.Context, pct int) error {
	if pct < 1 {
		pct = 1
	}
	if pct > 100 {
		pct = 100
	}
	_, err := desktop.Output(ctx, 3*time.Second, "brightnessctl", "-c", "backlight", "set", fmt.Sprintf("%d%%", pct))
	return err
}

// Player is an MPRIS media player.
type Player struct {
	Bus     string `json:"bus"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Album   string `json:"album"`
	ArtURL  string `json:"art_url,omitempty"`
	CanNext bool   `json:"can_next"`
	CanPrev bool   `json:"can_prev"`
}

func sessionBus() (*dbus.Conn, error) {
	addr := desktop.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if addr == "" {
		return nil, errors.New("no session bus")
	}
	conn, err := dbus.Dial(addr)
	if err != nil {
		return nil, err
	}
	if err := conn.Auth(nil); err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.Hello(); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// Players lists MPRIS players, playing ones first.
func Players(ctx context.Context) ([]Player, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	conn, err := sessionBus()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var names []string
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		return nil, err
	}
	var out []Player
	for _, n := range names {
		if !strings.HasPrefix(n, "org.mpris.MediaPlayer2.") {
			continue
		}
		obj := conn.Object(n, "/org/mpris/MediaPlayer2")
		// D-Bus calls wait forever by default: a frozen player gets one
		// second in all, then is listed with what it answered.
		pctx, pcancel := context.WithTimeout(ctx, time.Second)
		get := func(iface, prop string) (v dbus.Variant, err error) {
			err = obj.CallWithContext(pctx, "org.freedesktop.DBus.Properties.Get", 0, iface, prop).Store(&v)
			return v, err
		}
		p := Player{Bus: n, Name: strings.TrimPrefix(n, "org.mpris.MediaPlayer2.")}
		if v, err := get("org.mpris.MediaPlayer2", "Identity"); err == nil {
			if s, ok := v.Value().(string); ok && s != "" {
				p.Name = s
			}
		}
		if v, err := get("org.mpris.MediaPlayer2.Player", "PlaybackStatus"); err == nil {
			p.Status, _ = v.Value().(string)
		}
		if v, err := get("org.mpris.MediaPlayer2.Player", "CanGoNext"); err == nil {
			p.CanNext, _ = v.Value().(bool)
		}
		if v, err := get("org.mpris.MediaPlayer2.Player", "CanGoPrevious"); err == nil {
			p.CanPrev, _ = v.Value().(bool)
		}
		if v, err := get("org.mpris.MediaPlayer2.Player", "Metadata"); err == nil {
			if md, ok := v.Value().(map[string]dbus.Variant); ok {
				p.Title, _ = md["xesam:title"].Value().(string)
				p.Album, _ = md["xesam:album"].Value().(string)
				if a, ok := md["xesam:artist"].Value().([]string); ok {
					p.Artist = strings.Join(a, ", ")
				}
				if u, ok := md["mpris:artUrl"].Value().(string); ok && strings.HasPrefix(u, "http") {
					p.ArtURL = u
				}
			}
		}
		pcancel()
		out = append(out, p)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Status == "Playing" && out[j-1].Status != "Playing"; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, nil
}

// PlayerAction sends play-pause, next, previous or stop to a player (the
// first one when bus is empty).
func PlayerAction(ctx context.Context, bus, action string) error {
	method := map[string]string{"play-pause": "PlayPause", "next": "Next", "previous": "Previous", "stop": "Stop", "play": "Play", "pause": "Pause"}[action]
	if method == "" {
		return fmt.Errorf("unknown player action %q", action)
	}
	if bus == "" {
		ps, err := Players(ctx)
		if err != nil {
			return err
		}
		if len(ps) == 0 {
			return errors.New("no media player is running")
		}
		bus = ps[0].Bus
	}
	if !strings.HasPrefix(bus, "org.mpris.MediaPlayer2.") {
		return errors.New("invalid player")
	}
	conn, err := sessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return conn.Object(bus, "/org/mpris/MediaPlayer2").CallWithContext(ctx, "org.mpris.MediaPlayer2.Player."+method, 0).Err
}
