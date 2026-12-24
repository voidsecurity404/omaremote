// Package config loads, validates and atomically saves Omaremote's settings.
//
// Two files live in the config directory, both 0600 inside a 0700 folder:
// config.json holds ordinary settings, secrets.json the bot token, the PIN
// hash and the other credentials. They are separate so the settings can be
// shown, diffed and backed up without ever printing a secret.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"omaremote/internal/i18n"
	"omaremote/internal/paths"
)

// Tunnel providers.
const (
	TunnelCloudflared = "cloudflared"
	TunnelManual      = "manual"
	TunnelNone        = "none"
)

// Config is the user-editable settings file.
type Config struct {
	AdminID     int64          `json:"admin_id"`
	Language    string         `json:"language"` // ru | en
	Autostart   bool           `json:"autostart"`
	DeviceName  string         `json:"device_name,omitempty"`
	TelegramAPI string         `json:"telegram_api,omitempty"`
	Tunnel      TunnelConfig   `json:"tunnel"`
	Security    SecurityConfig `json:"security"`
	Alerts      AlertsConfig   `json:"alerts"`
	Shell       ShellConfig    `json:"shell"`
	Files       FilesConfig    `json:"files"`
	Privacy     PrivacyConfig  `json:"privacy"`
	Claude      ClaudeConfig   `json:"claude"`
	Macros      []Macro        `json:"macros"`
	// Prompts are ready-made messages for Claude; null means the built-in ones.
	Prompts []string `json:"claude_prompts,omitempty"`
}

// TunnelConfig decides how the WebApp is reached from the internet.
type TunnelConfig struct {
	Provider        string `json:"provider"`
	PublicURL       string `json:"public_url,omitempty"`
	ListenAddr      string `json:"listen_addr"`
	CloudflaredPath string `json:"cloudflared_path,omitempty"`
}

// SecurityConfig tunes WebApp authentication.
type SecurityConfig struct {
	ElevationMinutes      int  `json:"elevation_minutes"`
	SessionIdleMinutes    int  `json:"session_idle_minutes"`
	SessionMaxHours       int  `json:"session_max_hours"`
	InitDataMaxAgeMinutes int  `json:"init_data_max_age_minutes"`
	AllowShellInChat      bool `json:"allow_shell_in_chat"`
	// ChatControls brings back the chat buttons and commands as a fallback.
	// Off by default: the chat only opens the Mini App, where everything
	// sits behind the PIN / Face ID.
	ChatControls bool `json:"chat_controls"`
}

// AlertsConfig selects which events are pushed to Telegram.
type AlertsConfig struct {
	Online               bool    `json:"online"`
	Power                bool    `json:"power"`
	Battery              bool    `json:"battery"`
	BatteryThreshold     int     `json:"battery_threshold"`
	Temperature          bool    `json:"temperature"`
	TemperatureThreshold float64 `json:"temperature_threshold"`
	Disk                 bool    `json:"disk"`
	DiskThreshold        int     `json:"disk_threshold"`
	Unauthorized         bool    `json:"unauthorized"`
	ForwardNotifications bool    `json:"forward_notifications"`
}

// ShellConfig controls one-shot commands sent from chat or the WebApp.
type ShellConfig struct {
	ExecShell      string `json:"exec_shell"`
	TerminalShell  string `json:"terminal_shell,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	MaxTerminals   int    `json:"max_terminals"`
}

// ClaudeConfig controls the Claude Code session that is kept running for the
// Mini App's Claude tab.
type ClaudeConfig struct {
	Enabled bool `json:"enabled"`
	// Dir is the folder Claude works in. Empty: ~/Work when it exists,
	// otherwise the home folder.
	Dir string `json:"dir,omitempty"`
	// Command is the program to run (default: claude).
	Command string `json:"command,omitempty"`
	// NoNotify turns off the chat message when Claude finishes or asks for
	// something while nobody is looking.
	NoNotify bool `json:"no_notify,omitempty"`
}

// WorkDir resolves the folder Claude works in.
func (c ClaudeConfig) WorkDir() string {
	if d := strings.TrimSpace(c.Dir); d != "" {
		return ExpandHome(d)
	}
	work := filepath.Join(paths.Home(), "Work")
	if st, err := os.Stat(work); err == nil && st.IsDir() {
		return work
	}
	return paths.Home()
}

// FilesConfig controls the file manager and uploads.
type FilesConfig struct {
	UploadDir     string `json:"upload_dir"`
	MaxUploadMB   int    `json:"max_upload_mb"`
	ShowHidden    bool   `json:"show_hidden"`
	CameraDevice  string `json:"camera_device,omitempty"`
	RecordSeconds int    `json:"record_seconds"`
}

// PrivacyConfig controls what the person sitting at the computer is told.
type PrivacyConfig struct {
	NotifyLocalSessions bool `json:"notify_local_sessions"`
	NotifyLocalCapture  bool `json:"notify_local_capture"`
}

// Macro is a user-defined one-tap command.
type Macro struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Icon    string `json:"icon,omitempty"`
	Command string `json:"command"`
	Confirm bool   `json:"confirm,omitempty"`
}

// Secrets holds credentials. It is never sent to the WebApp or printed.
type Secrets struct {
	BotToken      string `json:"bot_token,omitempty"`
	PinHash       string `json:"pin_hash,omitempty"`
	BiometricHash string `json:"biometric_hash,omitempty"`
	PathSecret    string `json:"path_secret,omitempty"`
}

// Default returns the settings a fresh installation starts with.
func Default() Config {
	return Config{
		Language:  i18n.Default(),
		Autostart: true,
		Tunnel: TunnelConfig{
			Provider:   TunnelCloudflared,
			ListenAddr: "127.0.0.1:0",
		},
		Security: SecurityConfig{
			ElevationMinutes:      10,
			SessionIdleMinutes:    30,
			SessionMaxHours:       12,
			InitDataMaxAgeMinutes: 60,
			AllowShellInChat:      true,
		},
		Alerts: AlertsConfig{
			Online:               true,
			Power:                true,
			Battery:              true,
			BatteryThreshold:     15,
			Temperature:          true,
			TemperatureThreshold: 92,
			Disk:                 true,
			DiskThreshold:        95,
			Unauthorized:         true,
		},
		Shell: ShellConfig{
			ExecShell:      "bash",
			TimeoutSeconds: 60,
			MaxTerminals:   8,
		},
		Claude: ClaudeConfig{Enabled: true},
		Files: FilesConfig{
			UploadDir:     "~/Downloads/Omaremote",
			MaxUploadMB:   512,
			RecordSeconds: 15,
		},
		Privacy: PrivacyConfig{
			NotifyLocalSessions: true,
			NotifyLocalCapture:  false,
		},
		Macros: []Macro{
			{ID: "disk", Name: "Disk", Icon: "💾", Command: "df -h -x tmpfs -x devtmpfs -x efivarfs"},
			{ID: "ip", Name: "IP", Icon: "🌐", Command: "ip -br -c=never address; echo; curl -s --max-time 5 https://ifconfig.me || true"},
			{ID: "updates", Name: "Updates", Icon: "📦", Command: "checkupdates 2>/dev/null | head -50 || echo 'checkupdates is not available'"},
		},
	}
}

var (
	macroIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	tokenRe   = regexp.MustCompile(`^[0-9]{5,16}:[A-Za-z0-9_-]{30,64}$`)

	errInvalid = errors.New("invalid configuration")
)

// ValidToken reports whether s has the shape of a Telegram bot token.
func ValidToken(s string) bool { return tokenRe.MatchString(s) }

// Normalize fills zero values with defaults and clamps out-of-range numbers.
func (c *Config) Normalize() {
	d := Default()
	// Only Russian and English: anything else (an older "uz" or "auto")
	// becomes the installation default until the admin picks one.
	if !i18n.Supported(c.Language) {
		c.Language = d.Language
	}
	switch c.Tunnel.Provider {
	case TunnelCloudflared, TunnelManual, TunnelNone:
	default:
		c.Tunnel.Provider = d.Tunnel.Provider
	}
	if strings.TrimSpace(c.Tunnel.ListenAddr) == "" {
		c.Tunnel.ListenAddr = d.Tunnel.ListenAddr
	}
	clamp := func(v *int, lo, hi, def int) {
		if *v == 0 {
			*v = def
		}
		if *v < lo {
			*v = lo
		}
		if *v > hi {
			*v = hi
		}
	}
	clamp(&c.Security.ElevationMinutes, 1, 120, d.Security.ElevationMinutes)
	clamp(&c.Security.SessionIdleMinutes, 5, 24*60, d.Security.SessionIdleMinutes)
	clamp(&c.Security.SessionMaxHours, 1, 7*24, d.Security.SessionMaxHours)
	clamp(&c.Security.InitDataMaxAgeMinutes, 1, 24*60, d.Security.InitDataMaxAgeMinutes)
	clamp(&c.Alerts.BatteryThreshold, 1, 99, d.Alerts.BatteryThreshold)
	clamp(&c.Alerts.DiskThreshold, 50, 100, d.Alerts.DiskThreshold)
	if c.Alerts.TemperatureThreshold <= 0 {
		c.Alerts.TemperatureThreshold = d.Alerts.TemperatureThreshold
	}
	if c.Shell.ExecShell == "" {
		c.Shell.ExecShell = d.Shell.ExecShell
	}
	clamp(&c.Shell.TimeoutSeconds, 1, 3600, d.Shell.TimeoutSeconds)
	clamp(&c.Shell.MaxTerminals, 1, 32, d.Shell.MaxTerminals)
	if strings.TrimSpace(c.Files.UploadDir) == "" {
		c.Files.UploadDir = d.Files.UploadDir
	}
	clamp(&c.Files.MaxUploadMB, 1, 4096, d.Files.MaxUploadMB)
	clamp(&c.Files.RecordSeconds, 3, 300, d.Files.RecordSeconds)
	if c.Macros == nil {
		c.Macros = []Macro{}
	}
}

// Validate rejects settings that cannot work.
func (c *Config) Validate() error {
	if c.AdminID < 0 {
		return fmt.Errorf("%w: admin_id must be a positive Telegram user id", errInvalid)
	}
	if c.Tunnel.Provider == TunnelManual {
		if !strings.HasPrefix(c.Tunnel.PublicURL, "https://") {
			return fmt.Errorf("%w: tunnel.public_url must start with https://", errInvalid)
		}
	}
	if len(c.Prompts) > 50 {
		return fmt.Errorf("%w: too many prompts", errInvalid)
	}
	for _, p := range c.Prompts {
		if strings.TrimSpace(p) == "" || len(p) > 4096 {
			return fmt.Errorf("%w: a prompt is empty or too long", errInvalid)
		}
	}
	seen := map[string]bool{}
	for _, m := range c.Macros {
		if !macroIDRe.MatchString(m.ID) {
			return fmt.Errorf("%w: macro id %q must be lowercase letters, digits, - or _", errInvalid, m.ID)
		}
		if seen[m.ID] {
			return fmt.Errorf("%w: duplicate macro id %q", errInvalid, m.ID)
		}
		seen[m.ID] = true
		if strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Command) == "" {
			return fmt.Errorf("%w: macro %q needs a name and a command", errInvalid, m.ID)
		}
		if len(m.Name) > 64 || len(m.Command) > 4096 || len(m.Icon) > 16 {
			return fmt.Errorf("%w: macro %q is too long", errInvalid, m.ID)
		}
	}
	return nil
}

// ExpandHome turns a leading ~ into the home directory.
func ExpandHome(p string) string {
	if p == "~" {
		return paths.Home()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(paths.Home(), p[2:])
	}
	return p
}

// Store guards the config and secrets files.
type Store struct {
	mu      sync.RWMutex
	dir     string
	cfg     Config
	secrets Secrets
	// Restored names the files that were damaged and read from their copy.
	Restored []string
}

// Open loads (or initialises) the files in dir.
func Open(dir string) (*Store, error) {
	if err := paths.EnsureDir(dir); err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	for _, f := range []struct {
		name string
		read func(string) error
	}{
		{"config.json", func(p string) error { return readConfig(p, &s.cfg) }},
		{"secrets.json", func(p string) error { s.secrets = Secrets{}; return readJSON(p, &s.secrets) }},
	} {
		restored, err := recovered(filepath.Join(dir, f.name), f.read)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		if restored {
			s.Restored = append(s.Restored, f.name)
		}
	}
	s.cfg.Normalize()
	if s.secrets.PathSecret == "" {
		s.secrets.PathSecret = RandomHex(16)
	}
	if err := s.writeConfig(); err != nil {
		return nil, err
	}
	if err := s.writeSecrets(); err != nil {
		return nil, err
	}
	return s, nil
}

// Reload rereads both files from disk (after an external edit).
func (s *Store) Reload() error {
	var cfg Config
	var sec Secrets
	if err := readConfig(filepath.Join(s.dir, "config.json"), &cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := readJSON(filepath.Join(s.dir, "secrets.json"), &sec); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	if sec.PathSecret == "" {
		sec.PathSecret = s.secrets.PathSecret
	}
	s.secrets = sec
	s.mu.Unlock()
	return nil
}

// Dir returns the folder the files live in.
func (s *Store) Dir() string { return s.dir }

// Get returns a copy of the settings.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.cfg
	c.Macros = append([]Macro(nil), s.cfg.Macros...)
	return c
}

// Secrets returns a copy of the credentials.
func (s *Store) Secrets() Secrets {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.secrets
}

// Update applies fn to a copy, validates it and saves it.
func (s *Store) Update(fn func(*Config) error) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cfg
	next.Macros = append([]Macro(nil), s.cfg.Macros...)
	if err := fn(&next); err != nil {
		return s.cfg, err
	}
	next.Normalize()
	if err := next.Validate(); err != nil {
		return s.cfg, err
	}
	prev := s.cfg
	s.cfg = next
	if err := s.writeConfig(); err != nil {
		s.cfg = prev
		return prev, err
	}
	return next, nil
}

// UpdateSecrets applies fn to the credentials and saves them.
func (s *Store) UpdateSecrets(fn func(*Secrets) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.secrets
	if err := fn(&next); err != nil {
		return err
	}
	prev := s.secrets
	s.secrets = next
	if err := s.writeSecrets(); err != nil {
		s.secrets = prev
		return err
	}
	return nil
}

func (s *Store) writeConfig() error {
	return writeJSON(filepath.Join(s.dir, "config.json"), s.cfg)
}

func (s *Store) writeSecrets() error {
	return writeJSON(filepath.Join(s.dir, "secrets.json"), s.secrets)
}

// readConfig reads path over the defaults. The default macros are set aside
// first: decoding into a filled slice reuses its elements, so a saved macro
// without an icon would pick up the icon of the default in its place.
func readConfig(path string, c *Config) error {
	*c = Default()
	macros := c.Macros
	c.Macros = nil
	err := readJSON(path, c)
	if c.Macros == nil {
		c.Macros = macros
	}
	return err
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

// writeJSON replaces path as a whole, and then its copy: a file damaged by a
// power cut or a slip of the editor must not lock the owner out.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := paths.WriteFile(path, b); err != nil {
		return err
	}
	return paths.WriteFile(path+".bak", b)
}

// recovered reads path with read, falling back to its copy. The damaged file
// is kept as path.broken.
func recovered(path string, read func(string) error) (bool, error) {
	err := read(path)
	if st, serr := os.Stat(path); err == nil && serr == nil && st.Size() == 0 {
		err = errors.New("the file is empty")
	}
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return false, err // not there at all: a fresh start, or a wanted one
	}
	if read(path+".bak") != nil {
		return false, read(path)
	}
	_ = os.Rename(path, path+".broken")
	return true, nil
}

// RandomHex returns n random bytes, hex encoded.
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// MaskToken shows the bot id and the last four characters only.
func MaskToken(t string) string {
	if t == "" {
		return ""
	}
	id, rest, ok := strings.Cut(t, ":")
	if !ok || len(rest) < 4 {
		return "••••"
	}
	return id + ":••••" + rest[len(rest)-4:]
}
