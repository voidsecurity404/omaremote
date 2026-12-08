// Package omarchy wraps the Omarchy desktop's own commands: themes,
// backgrounds, night light, idle, do-not-disturb and power profiles.
package omarchy

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"omaremote/internal/desktop"
)

// Available reports whether this is an Omarchy desktop.
func Available() bool { return desktop.Has("omarchy") }

// State summarises the toggles.
type State struct {
	Available     bool     `json:"available"`
	Theme         string   `json:"theme"`
	Themes        []string `json:"themes"`
	Nightlight    bool     `json:"nightlight"`
	StayAwake     bool     `json:"stay_awake"`
	Silenced      bool     `json:"silenced"`
	PowerProfile  string   `json:"power_profile"`
	PowerProfiles []string `json:"power_profiles"`
}

func run(ctx context.Context, args ...string) (string, error) {
	b, err := desktop.Output(ctx, 20*time.Second, "omarchy", args...)
	return strings.TrimSpace(string(b)), err
}

// Get reads the current state.
func Get(ctx context.Context) State {
	s := State{Available: Available()}
	if s.Available {
		s.Theme, _ = run(ctx, "theme", "current")
		s.Themes = Themes(ctx)
		if out, err := run(ctx, "toggle", "nightlight", "--status"); err == nil {
			s.Nightlight = jsonEnabled(out)
		}
		if out, err := run(ctx, "toggle", "idle", "status"); err == nil {
			s.StayAwake = jsonEnabled(out)
		}
		if b, err := desktop.Output(ctx, 5*time.Second, "omarchy-shell", "notifications", "isDnd"); err == nil {
			s.Silenced = strings.TrimSpace(string(b)) == "on"
		}
	}
	if desktop.Has("powerprofilesctl") {
		if b, err := desktop.Output(ctx, 3*time.Second, "powerprofilesctl", "get"); err == nil {
			s.PowerProfile = strings.TrimSpace(string(b))
		}
		if b, err := desktop.Output(ctx, 3*time.Second, "powerprofilesctl", "list"); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
				if strings.HasSuffix(line, ":") && !strings.Contains(line, " ") {
					s.PowerProfiles = append(s.PowerProfiles, strings.TrimSuffix(line, ":"))
				}
			}
		}
	}
	return s
}

// jsonEnabled reads {"enabled": true} from Omarchy's toggle status output.
func jsonEnabled(out string) bool {
	var v struct {
		Enabled bool `json:"enabled"`
	}
	return json.Unmarshal([]byte(out), &v) == nil && v.Enabled
}

var themeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

// Themes lists installed themes.
func Themes(ctx context.Context) []string {
	out, err := run(ctx, "theme", "list")
	if err != nil {
		return nil
	}
	var list []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" && themeRe.MatchString(l) {
			list = append(list, l)
		}
	}
	return list
}

// SetTheme applies a theme by name (as listed by Themes).
func SetTheme(ctx context.Context, name string) error {
	if !themeRe.MatchString(name) {
		return errors.New("invalid theme name")
	}
	found := false
	for _, t := range Themes(ctx) {
		if t == name {
			found = true
		}
	}
	if !found {
		return errors.New("unknown theme")
	}
	_, err := desktop.Output(ctx, 60*time.Second, "omarchy", "theme", "set", name)
	return err
}

// NextBackground cycles the wallpaper.
func NextBackground(ctx context.Context) error {
	_, err := run(ctx, "theme", "bg", "next")
	return err
}

// Toggle flips one of: nightlight, idle (stay awake), silence.
func Toggle(ctx context.Context, what string, on bool) error {
	switch what {
	case "nightlight":
		cur := Get(ctx).Nightlight
		if cur == on {
			return nil
		}
		_, err := run(ctx, "toggle", "nightlight")
		return err
	case "stay_awake":
		arg := "allow-idle"
		if on {
			arg = "stay-awake"
		}
		_, err := run(ctx, "toggle", "idle", arg)
		return err
	case "silence":
		arg := "off"
		if on {
			arg = "on"
		}
		_, err := desktop.Output(ctx, 5*time.Second, "omarchy-shell", "notifications", "setDnd", arg)
		return err
	}
	return errors.New("unknown toggle")
}

var profileRe = regexp.MustCompile(`^[a-z-]{1,32}$`)

// SetPowerProfile switches power-profiles-daemon's profile.
func SetPowerProfile(ctx context.Context, p string) error {
	if !profileRe.MatchString(p) {
		return errors.New("invalid power profile")
	}
	_, err := desktop.Output(ctx, 5*time.Second, "powerprofilesctl", "set", p)
	return err
}
