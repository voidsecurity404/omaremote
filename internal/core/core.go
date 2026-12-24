// Package core declares what the bot, the WebApp server and the control
// socket need from the running daemon, so they do not depend on it directly.
package core

import (
	"context"
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/auth"
	"omaremote/internal/changes"
	"omaremote/internal/config"
	"omaremote/internal/power"
	"omaremote/internal/screen"
	"omaremote/internal/shellexec"
	"omaremote/internal/sysinfo"
	"omaremote/internal/tasks"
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
	Language      string         `json:"language"` // ru or en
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

// Reasons the Claude session is not running.
const (
	ClaudeMissing = "missing" // the claude program is not installed
	ClaudeBadDir  = "bad_dir" // the configured folder does not exist
	ClaudeExited  = "exited"  // it stopped right after starting
	ClaudeFailed  = "failed"  // it could not be started
)

// ClaudeState describes the Claude Code session kept running by the daemon.
type ClaudeState struct {
	Enabled bool   `json:"enabled"`
	ID      string `json:"id"` // terminal id, "" while it is not running
	Dir     string `json:"dir"`
	Error   string `json:"error"` // one of the Claude* reasons, or ""
}

// Levels of a Check.
const (
	LevelOK    = "ok"
	LevelWarn  = "warn"
	LevelError = "err"
)

// Check is one line of the health page.
type Check struct {
	ID     string `json:"id"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
}

// UpdateState describes the installed version and a newer one, if any.
type UpdateState struct {
	Current    string `json:"current"`
	Latest     string `json:"latest"`
	Available  bool   `json:"available"`
	Possible   bool   `json:"possible"` // this installation can update itself
	State      string `json:"state"`    // "", downloading or installing
	Error      string `json:"error"`
	CheckError string `json:"check_error"`
}

// ClaudeDir is a folder Claude can work in.
type ClaudeDir struct {
	Path   string `json:"path"`
	Recent bool   `json:"recent"` // it has a conversation to go on with
}

// Host is the running daemon.
type Host interface {
	Config() config.Config
	Store() *config.Store
	Audit() *audit.Log
	Power() *power.Controller
	Terminals() *terminal.Manager
	// Claude describes the Claude Code session kept running.
	Claude() ClaudeState
	// ClaudeAnswer is the text of its last answer.
	ClaudeAnswer() string
	// RestartClaude starts Claude again, going on with its conversation or
	// with a fresh one.
	RestartClaude(source string, fresh bool)
	// ClaudeDirs lists folders to work in, the latest first.
	ClaudeDirs() []ClaudeDir
	// Changes holds what the files Claude edits looked like before.
	Changes() *changes.Store
	Jobs() *shellexec.Runner
	Tasks() *tasks.Manager
	History() *sysinfo.History
	Health(ctx context.Context) []Check
	Update(ctx context.Context) UpdateState
	StartUpdate(source string) error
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
	// FactorsChanged is called after the PIN or Face ID changed, or every
	// session was revoked: the chat has to be unlocked again, and its command
	// menu follows whether chat controls can be used (they need a PIN).
	FactorsChanged()
	// SecurityEvent reports a failed authentication attempt.
	SecurityEvent(source, detail string)
	// Lang is the language the admin picked: ru or en.
	Lang() string
}

// Notifier pushes messages to the admin's chat.
type Notifier interface {
	SendText(text string) error
	// SendPanel sends text with a button that opens the Mini App on a tab.
	SendPanel(text, tab string) error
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
