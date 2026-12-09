// Package core declares what the bot, the WebApp server and the control
// socket need from the running daemon, so they do not depend on it directly.
package core

import (
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/auth"
	"omaremote/internal/config"
	"omaremote/internal/power"
	"omaremote/internal/screen"
	"omaremote/internal/shellexec"
	"omaremote/internal/sysinfo"
	"omaremote/internal/terminal"
)

// Bot states.
const (
	BotOff      = "off"
	BotStarting = "starting"
	BotOnline   = "online"
	BotError    = "error"
)

// Tunnel states.
const (
	TunnelOff      = "off"
	TunnelStarting = "starting"
	TunnelReady    = "ready"
	TunnelError    = "error"
	TunnelMissing  = "missing"
)

// Status is the daemon's state as shown in the bar panel and the WebApp.
type Status struct {
	Version       string         `json:"version"`
	StartedAt     time.Time      `json:"started_at"`
	Configured    bool           `json:"configured"`
	Enabled       bool           `json:"enabled"`
	AdminID       int64          `json:"admin_id"`
	TokenMasked   string         `json:"token_masked"`
	Language      string         `json:"language"`        // the setting: auto, uz, ru or en
	LanguageUsed  string         `json:"language_active"` // what auto resolves to
	Autostart     bool           `json:"autostart"`
	BotState      string         `json:"bot_state"`
	BotUsername   string         `json:"bot_username"`
	BotError      string         `json:"bot_error"`
	TunnelProv    string         `json:"tunnel_provider"`
	TunnelState   string         `json:"tunnel_state"`
	TunnelError   string         `json:"tunnel_error"`
	WebAppURL     string         `json:"webapp_url"`
	Sessions      int            `json:"sessions"`
	Terminals     int            `json:"terminals"`
	Viewers       int            `json:"viewers"`
	LiveScreens   int            `json:"live_screens"`
	Jobs          int            `json:"jobs"`
	Active        bool           `json:"active"`
	PendingPower  *power.Pending `json:"pending_power"`
	PinSet        bool           `json:"pin_set"`
	BiometricSet  bool           `json:"biometric_set"`
	DiskEncrypted bool           `json:"disk_encrypted"`
	LastActivity  *audit.Entry   `json:"last_activity"`
	Warnings      []string       `json:"warnings"`
}

// Host is the running daemon.
type Host interface {
	Config() config.Config
	Store() *config.Store
	Audit() *audit.Log
	Power() *power.Controller
	Terminals() *terminal.Manager
	Jobs() *shellexec.Runner
	Sys() *sysinfo.Sampler
	Recorder() *screen.Recorder
	Sessions() *auth.Sessions
	PINLimiter() *auth.Limiter
	Status() Status
	WebAppURL() string
	// Panic ends every remote session, stops the bot and the tunnel, locks the
	// screen and turns autostart off until re-enabled at the computer.
	Panic(source string)
	// LiveScreen tracks open live-view streams.
	LiveScreen(delta int)
	// Changed asks for a fresh status broadcast.
	Changed()
	// SettingsChanged applies edited settings to running parts (limits, the
	// bot's command menu).
	SettingsChanged()
	// Notifier returns the Telegram side for pushing messages to the admin,
	// or nil while the bot is not running.
	Notifier() Notifier
	// SecurityEvent reports a failed authentication attempt.
	SecurityEvent(source, detail string)
	// Lang is the language to speak to the admin in (uz, ru or en): the
	// setting, or for auto their Telegram app's language.
	Lang() string
	// SeenLanguage records the admin's Telegram language (a language_code
	// from a message or a WebApp login).
	SeenLanguage(code string)
}

// Notifier pushes messages to the admin's chat.
type Notifier interface {
	SendText(text string) error
	SendPhoto(data []byte, name, caption string) error
	SendFile(path, caption string) error
	SendVideo(path, caption string) error
}

// Audit is a helper for recording an action.
func Audit(h Host, source, action, detail string, err error) {
	h.Audit().Add(audit.Entry{Source: source, Action: action, Detail: detail, OK: err == nil})
}

// NeedsSecondFactor reports whether elevation is enforced (a PIN or a
// biometric key has been set up).
func NeedsSecondFactor(s config.Secrets) bool { return s.PinHash != "" || s.BiometricHash != "" }
