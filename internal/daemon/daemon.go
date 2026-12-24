// Package daemon wires every part together and owns their lifecycle.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"omaremote/internal/alerts"
	"omaremote/internal/audit"
	"omaremote/internal/auth"
	"omaremote/internal/bot"
	"omaremote/internal/changes"
	"omaremote/internal/config"
	"omaremote/internal/control"
	"omaremote/internal/core"
	"omaremote/internal/desktop"
	"omaremote/internal/events"
	"omaremote/internal/i18n"
	"omaremote/internal/paths"
	"omaremote/internal/power"
	"omaremote/internal/screen"
	"omaremote/internal/shellexec"
	"omaremote/internal/sysinfo"
	"omaremote/internal/tasks"
	"omaremote/internal/terminal"
	"omaremote/internal/tg"
	"omaremote/internal/tunnel"
	"omaremote/internal/version"
	"omaremote/internal/web"
)

// App is the running daemon. It implements core.Host and control.Handler.
type App struct {
	log       *slog.Logger
	store     *config.Store
	auditLog  *audit.Log
	pwr       *power.Controller
	terms     *terminal.Manager
	jobs      *shellexec.Runner
	sys       *sysinfo.Sampler
	rec       *screen.Recorder
	sessions  *auth.Sessions
	pinLim    *auth.Limiter
	hub       *events.Hub[core.Status]
	tun       *tunnel.Manager
	started   time.Time
	encrypted bool

	// life serialises switching the remote on, off and over. Two at once would
	// leave a second bot or web server running that nothing stops.
	life sync.Mutex

	mu         sync.Mutex
	enabled    bool
	bot        *bot.Bot
	botCancel  context.CancelFunc
	botDone    chan struct{}
	botState   string
	botUser    string
	botErr     string
	web        *web.Server
	webAddr    string
	live       int
	onlineSent bool
	secAlerts  map[string]time.Time
	debounce   *time.Timer
	ctx        context.Context

	upd        core.UpdateState
	updChecked time.Time

	claude  claudeKeeper
	tasks   *tasks.Manager
	history *sysinfo.History
	changes *changes.Store
}

// New opens the stores. Run starts everything.
func New(log *slog.Logger) (*App, error) {
	store, err := config.Open(paths.ConfigDir())
	if err != nil {
		return nil, err
	}
	al, err := audit.Open(filepath.Join(paths.StateDir(), "audit.jsonl"))
	if err != nil {
		return nil, err
	}
	cfg := store.Get()
	a := &App{
		log: log, store: store, auditLog: al,
		pwr:       power.New(),
		terms:     terminal.NewManager(cfg.Shell.MaxTerminals, cfg.Shell.TerminalShell),
		jobs:      shellexec.NewRunner(),
		sys:       sysinfo.NewSampler(),
		rec:       screen.NewRecorder(filepath.Join(paths.CacheDir(), "recordings")),
		sessions:  auth.NewSessions(time.Duration(cfg.Security.SessionIdleMinutes)*time.Minute, time.Duration(cfg.Security.SessionMaxHours)*time.Hour),
		pinLim:    auth.NewLimiter(5, 15*time.Minute, 15*time.Minute),
		hub:       events.NewHub[core.Status](),
		started:   time.Now(),
		botState:  core.BotOff,
		secAlerts: map[string]time.Time{},
		encrypted: power.DiskEncrypted(),
	}
	a.tasks = tasks.New(filepath.Join(paths.StateDir(), "tasks.json"), a.taskEnv(), log.With("part", "tasks"))
	a.changes = changes.Open(filepath.Join(paths.StateDir(), "claude-changes"))
	a.history = sysinfo.NewHistory(filepath.Join(paths.StateDir(), "history.json"))
	a.tun = tunnel.New(log.With("part", "tunnel"), a.onTunnel)
	a.terms.OnChange = a.Changed
	a.pwr.OnChange = func(*power.Pending) { a.Changed() }
	a.pwr.OnScheduled = a.scheduledPower
	return a, nil
}

// Run serves until ctx ends.
func (a *App) Run(ctx context.Context) error {
	a.ctx = ctx
	ctl, err := control.Listen(paths.ControlSocket(), a)
	if err != nil {
		return err
	}
	defer ctl.Close()
	a.log.Info("omaremote started", "version", version.String(), "config", a.store.Dir())

	go alerts.New(a, a.log.With("part", "alerts")).Run(ctx)
	go a.forwardAudit(ctx)
	a.watchdog(ctx)
	saved := make(chan struct{})
	go func() { a.history.Run(ctx); close(saved) }()
	go a.tasks.Loop(ctx)
	a.reportRestored()
	for _, r := range a.tasks.TakeLost() {
		if r.Notify {
			a.tell(a.taskNotice(r), "tasks")
		}
	}

	cfg := a.store.Get()
	if cfg.Autostart && a.configured() {
		if err := a.Enable("system"); err != nil {
			a.log.Warn("autostart failed", "err", err)
		}
	}
	a.Changed()
	<-ctx.Done()
	a.log.Info("shutting down")
	a.life.Lock()
	defer a.life.Unlock()
	a.tasks.Close()
	a.stopRemote()
	a.terms.Close()
	<-saved
	a.auditLog.Close()
	return nil
}

// forwardAudit refreshes the widget's "last activity" line.
func (a *App) forwardAudit(ctx context.Context) {
	ch, unsub := a.auditLog.Subscribe()
	defer unsub()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			a.Changed()
		}
	}
}

func (a *App) configured() bool {
	return a.store.Get().AdminID > 0 && a.store.Secrets().BotToken != ""
}

// --- enable / disable ------------------------------------------------------------

// Enable starts the bot, the WebApp server and the tunnel.
func (a *App) Enable(source string) error {
	a.life.Lock()
	defer a.life.Unlock()
	return a.enableLocked(source)
}

func (a *App) enableLocked(source string) error {
	if a.ctx != nil && a.ctx.Err() != nil {
		return errors.New("omaremote is shutting down")
	}
	if !a.configured() {
		return errors.New("set the bot token and your Telegram ID first")
	}
	a.mu.Lock()
	a.enabled = true
	a.mu.Unlock()
	a.startBot()
	if err := a.startWeb(); err != nil {
		a.log.Error("web server failed", "err", err)
	}
	a.syncClaude()
	a.auditLog.Add(audit.Entry{Source: source, Action: "enable", OK: true})
	a.Changed()
	return nil
}

// Disable stops all remote access.
func (a *App) Disable(source string) {
	a.life.Lock()
	defer a.life.Unlock()
	a.disableLocked(source)
}

func (a *App) disableLocked(source string) {
	a.mu.Lock()
	a.enabled = false
	a.mu.Unlock()
	a.stopRemote()
	a.auditLog.Add(audit.Entry{Source: source, Action: "disable", OK: true})
	a.Changed()
}

func (a *App) stopRemote() {
	a.stopBot()
	a.tun.Stop()
	a.mu.Lock()
	w := a.web
	a.web, a.webAddr = nil, ""
	a.mu.Unlock()
	if w != nil {
		w.Close()
	}
	a.sessions.RevokeAll()
	a.stopClaude()
	a.terms.KillAll()
	a.jobs.StopAll()
	a.tasks.StopAll()
}

func (a *App) startBot() {
	a.stopBot()
	cfg := a.store.Get()
	sec := a.store.Secrets()
	ctx, cancel := context.WithCancel(context.Background())
	b := bot.New(a, sec.BotToken, cfg.TelegramAPI, cfg.AdminID, a.log.With("part", "bot"))
	done := make(chan struct{})
	a.mu.Lock()
	a.bot, a.botCancel, a.botDone = b, cancel, done
	a.mu.Unlock()
	go func() {
		defer close(done)
		err := b.Run(ctx, func(state, user, errText string) {
			a.mu.Lock()
			first := state == core.BotOnline && !a.onlineSent
			if first {
				a.onlineSent = true
			}
			if a.bot == b {
				a.botState, a.botUser, a.botErr = state, user, errText
			}
			a.mu.Unlock()
			a.Changed()
			if first && a.store.Get().Alerts.Online {
				host, _ := os.Hostname()
				go b.SendText(i18n.T(a.Lang(), "alert.online", host, version.Version))
			}
		})
		if err != nil {
			a.log.Warn("bot stopped", "err", err)
		}
	}()
}

func (a *App) stopBot() {
	a.mu.Lock()
	cancel, done := a.botCancel, a.botDone
	a.bot, a.botCancel, a.botDone = nil, nil, nil
	a.botState, a.botUser, a.botErr = core.BotOff, "", ""
	a.mu.Unlock()
	if cancel != nil {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
}

func (a *App) startWeb() error {
	cfg := a.store.Get()
	a.mu.Lock()
	old := a.web
	a.web = nil
	a.mu.Unlock()
	if old != nil {
		old.Close()
	}
	a.tun.Stop()
	if cfg.Tunnel.Provider == config.TunnelNone {
		a.Changed()
		return nil
	}
	addr := cfg.Tunnel.ListenAddr
	if cfg.Tunnel.Provider == config.TunnelManual && strings.HasSuffix(addr, ":0") {
		addr = "127.0.0.1:8765" // a reverse proxy needs a fixed port
	}
	w := web.New(a, a.store.Secrets().PathSecret, a.log.With("part", "web"))
	bound, err := w.Listen(addr)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.web, a.webAddr = w, bound
	a.mu.Unlock()
	a.log.Info("webapp listening", "addr", bound)
	localAddr := bound
	if host, port, err := net.SplitHostPort(bound); err == nil && (host == "0.0.0.0" || host == "::") {
		localAddr = net.JoinHostPort("127.0.0.1", port)
	}
	a.tun.Start(cfg.Tunnel, localAddr, w.HealthPath())
	return nil
}

func (a *App) onTunnel(st tunnel.State) {
	a.Changed()
	a.mu.Lock()
	b := a.bot
	a.mu.Unlock()
	if b == nil {
		return
	}
	if st.State == core.TunnelReady {
		go b.UpdateMenuButton(a.WebAppURL())
	} else if st.State == core.TunnelError || st.State == core.TunnelMissing {
		go b.UpdateMenuButton("")
	}
}

// --- core.Host -----------------------------------------------------------------

func (a *App) Config() config.Config        { return a.store.Get() }
func (a *App) Store() *config.Store         { return a.store }
func (a *App) Audit() *audit.Log            { return a.auditLog }
func (a *App) Power() *power.Controller     { return a.pwr }
func (a *App) Terminals() *terminal.Manager { return a.terms }
func (a *App) Jobs() *shellexec.Runner      { return a.jobs }
func (a *App) History() *sysinfo.History    { return a.history }
func (a *App) Changes() *changes.Store      { return a.changes }
func (a *App) Sys() *sysinfo.Sampler        { return a.sys }
func (a *App) Recorder() *screen.Recorder   { return a.rec }
func (a *App) Sessions() *auth.Sessions     { return a.sessions }
func (a *App) PINLimiter() *auth.Limiter    { return a.pinLim }

// WebAppURL is the full Mini App URL, or "" while the tunnel is not ready.
func (a *App) WebAppURL() string {
	st := a.tun.State()
	if st.State != core.TunnelReady || st.URL == "" {
		return ""
	}
	a.mu.Lock()
	w := a.web
	a.mu.Unlock()
	if w == nil {
		return ""
	}
	return st.URL + w.Prefix() + "/"
}

// Notifier returns the bot when it is online.
func (a *App) Notifier() core.Notifier {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bot == nil || a.botState != core.BotOnline {
		return nil
	}
	return a.bot
}

// LiveScreen counts live-view streams.
func (a *App) LiveScreen(delta int) {
	a.mu.Lock()
	a.live += delta
	if a.live < 0 {
		a.live = 0
	}
	a.mu.Unlock()
	a.Changed()
}

// SecurityEvent audits a failed authentication and alerts the admin, at
// most once per kind every two minutes.
func (a *App) SecurityEvent(source, detail string) {
	a.auditLog.Add(audit.Entry{Source: source, Action: "security", Detail: detail, OK: false})
	cfg := a.store.Get()
	if !cfg.Alerts.Unauthorized {
		return
	}
	key := source + ":" + detail
	if i := strings.Index(key, " from "); i > 0 {
		key = key[:i]
	}
	a.mu.Lock()
	last := a.secAlerts[key]
	if time.Since(last) < 2*time.Minute {
		a.mu.Unlock()
		return
	}
	a.secAlerts[key] = time.Now()
	a.mu.Unlock()
	if n := a.Notifier(); n != nil {
		go n.SendText(i18n.T(a.Lang(), "alert.security", source, htmlEsc(detail)))
	}
}

func htmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Panic is the emergency stop.
func (a *App) Panic(source string) {
	a.log.Warn("panic", "source", source)
	a.auditLog.Add(audit.Entry{Source: source, Action: "panic", OK: true})
	a.pwr.Cancel()
	_, _ = a.store.Update(func(c *config.Config) error { c.Autostart = false; return nil })
	// Let the bot's last reply leave before it stops.
	time.Sleep(700 * time.Millisecond)
	a.life.Lock()
	a.mu.Lock()
	a.enabled = false
	a.mu.Unlock()
	a.stopRemote()
	a.life.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = a.pwr.Run(ctx, power.Lock)
	}()
	desktop.Notify("Omaremote", "🛑 Emergency stop ("+source+"). Remote access is off.", true)
	a.Changed()
}

// scheduledPower records how a scheduled power action went, and tells the
// admin when it failed: nobody is waiting for its answer.
func (a *App) scheduledPower(action string, err error) {
	a.auditLog.Add(audit.Entry{Source: audit.SourceSystem, Action: "power." + action, OK: err == nil})
	if err == nil {
		return
	}
	a.log.Warn("scheduled power action failed", "action", action, "err", err)
	if n := a.Notifier(); n != nil {
		go n.SendText("⚠️ " + i18n.T(a.Lang(), "power."+action) + ": " + htmlEsc(err.Error()))
	}
}

// Changed schedules a status broadcast (debounced).
func (a *App) Changed() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.debounce != nil {
		return
	}
	a.debounce = time.AfterFunc(120*time.Millisecond, func() {
		a.mu.Lock()
		a.debounce = nil
		a.mu.Unlock()
		a.hub.Publish(a.Status())
	})
}

// Status describes the daemon.
func (a *App) Status() core.Status {
	cfg := a.store.Get()
	sec := a.store.Secrets()
	tst := a.tun.State()
	a.mu.Lock()
	st := core.Status{
		Version: version.String(), StartedAt: a.started, Enabled: a.enabled,
		AdminID: cfg.AdminID, TokenMasked: config.MaskToken(sec.BotToken), Language: cfg.Language,
		Autostart: cfg.Autostart, BotState: a.botState, BotUsername: a.botUser, BotError: a.botErr,
		LiveScreens: a.live, DiskEncrypted: a.encrypted,
	}
	a.mu.Unlock()
	st.Configured = cfg.AdminID > 0 && sec.BotToken != ""
	st.TunnelProv = cfg.Tunnel.Provider
	st.TunnelState = tst.State
	st.TunnelError = tst.Error
	st.WebAppURL = a.WebAppURL()
	st.Sessions = a.sessions.Count()
	st.Terminals = a.terms.Running()
	st.Viewers = a.terms.Viewers()
	st.Jobs = a.jobs.Count() + a.tasks.Count()
	st.Active = st.Enabled && (st.Viewers > 0 || st.LiveScreens > 0 || st.Jobs > 0)
	st.PendingPower = a.pwr.Pending()
	st.PinSet = sec.PinHash != ""
	st.BiometricSet = sec.BiometricHash != ""
	if recent := a.auditLog.Recent(1); len(recent) > 0 {
		e := recent[0]
		st.LastActivity = &e
	}
	st.Warnings = []string{}
	if !st.Configured {
		st.Warnings = append(st.Warnings, "not_configured")
	}
	if tst.State == core.TunnelMissing {
		st.Warnings = append(st.Warnings, "cloudflared_missing")
	}
	if !core.NeedsSecondFactor(sec) {
		st.Warnings = append(st.Warnings, "no_second_factor")
	}
	return st
}

// SubscribeStatus streams status updates.
func (a *App) SubscribeStatus() (<-chan core.Status, func()) { return a.hub.Subscribe() }

// --- control socket ---------------------------------------------------------------

type setArgs struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// HandleControl executes a command from the CLI or the bar widget.
func (a *App) HandleControl(ctx context.Context, cmd string, raw json.RawMessage) (any, error) {
	switch cmd {
	case "status":
		return a.Status(), nil
	case "config":
		cfg := a.store.Get()
		return cfg, nil
	case "enable":
		err := a.Enable(audit.SourcePanel)
		return a.Status(), err
	case "disable":
		a.Disable(audit.SourcePanel)
		return a.Status(), nil
	case "toggle":
		a.life.Lock()
		defer a.life.Unlock()
		a.mu.Lock()
		on := a.enabled
		a.mu.Unlock()
		if on {
			a.disableLocked(audit.SourcePanel)
			return a.Status(), nil
		}
		err := a.enableLocked(audit.SourcePanel)
		return a.Status(), err
	case "set_token":
		var args struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, errors.New("invalid arguments")
		}
		return a.setToken(ctx, strings.TrimSpace(args.Token))
	case "set_admin":
		var args struct {
			AdminID json.Number `json:"admin_id"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, errors.New("invalid arguments")
		}
		id, err := strconv.ParseInt(strings.TrimSpace(args.AdminID.String()), 10, 64)
		if err != nil || id <= 0 {
			return nil, errors.New("the Telegram ID must be a positive number")
		}
		return a.setAdmin(id)
	case "set":
		var args setArgs
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, errors.New("invalid arguments")
		}
		return a.setOption(args)
	case "test":
		return a.selfTest(ctx)
	case "panic":
		a.Panic(audit.SourcePanel)
		return a.Status(), nil
	case "revoke_sessions":
		n := a.sessions.RevokeAll()
		k := a.terms.KillAll()
		a.jobs.StopAll()
		a.tasks.StopAll()
		a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "sessions.revoke_all", Detail: fmt.Sprintf("%d sessions, %d terminals", n, k), OK: true})
		a.FactorsChanged()
		return map[string]int{"sessions": n, "terminals": k}, nil
	case "pin_set":
		var args struct {
			PIN string `json:"pin"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, errors.New("invalid arguments")
		}
		hash, err := auth.HashPIN(args.PIN)
		if err != nil {
			return nil, err
		}
		if err := a.store.UpdateSecrets(func(s *config.Secrets) error { s.PinHash = hash; return nil }); err != nil {
			return nil, err
		}
		a.sessions.RevokeAll() // whoever knew the old PIN must not stay signed in
		a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "pin.set", OK: true})
		if n := a.Notifier(); n != nil {
			go n.SendText(i18n.T(a.Lang(), "alert.pin_changed", "panel"))
		}
		a.FactorsChanged()
		return a.Status(), nil
	case "pin_clear":
		err := a.store.UpdateSecrets(func(s *config.Secrets) error { s.PinHash = ""; return nil })
		a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "pin.clear", OK: err == nil})
		a.FactorsChanged()
		return a.Status(), err
	case "biometric_reset":
		err := a.store.UpdateSecrets(func(s *config.Secrets) error { s.BiometricHash = ""; return nil })
		a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "biometric.reset", OK: err == nil})
		a.Changed()
		return a.Status(), err
	case "audit":
		var args struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal(raw, &args)
		if args.Limit <= 0 {
			args.Limit = 20
		}
		return a.auditLog.Recent(args.Limit), nil
	case "reload":
		if err := a.store.Reload(); err != nil {
			return nil, err
		}
		a.applyConfig()
		return a.Status(), nil
	case "restart_tunnel":
		a.life.Lock()
		defer a.life.Unlock()
		a.mu.Lock()
		on := a.enabled
		a.mu.Unlock()
		if !on {
			return nil, errors.New("omaremote is off")
		}
		err := a.startWeb()
		return a.Status(), err
	case "claude_event":
		return nil, a.claudeEvent(raw)
	case "health":
		return a.Health(ctx), nil
	case "update_result":
		return nil, a.updateResult(raw)
	case "power_cancel":
		return map[string]bool{"cancelled": a.pwr.Cancel()}, nil
	}
	return nil, fmt.Errorf("unknown command %q", cmd)
}

func (a *App) setToken(ctx context.Context, token string) (any, error) {
	if !config.ValidToken(token) {
		return nil, errors.New("this does not look like a bot token (expected 123456789:AA…)")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	me, err := tg.New(token, a.store.Get().TelegramAPI).GetMe(cctx)
	if err != nil {
		if tg.IsUnauthorized(err) {
			return nil, errors.New("Telegram rejected this token")
		}
		return nil, fmt.Errorf("could not reach Telegram to check the token: %v", err)
	}
	if err := a.store.UpdateSecrets(func(s *config.Secrets) error { s.BotToken = token; return nil }); err != nil {
		return nil, err
	}
	a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "token.set", Detail: "@" + me.Username, OK: true})
	a.sessions.RevokeAll()
	a.restartIfEnabled()
	return map[string]string{"username": me.Username}, nil
}

func (a *App) setAdmin(id int64) (any, error) {
	prev := a.store.Get().AdminID
	if _, err := a.store.Update(func(c *config.Config) error { c.AdminID = id; return nil }); err != nil {
		return nil, err
	}
	a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "admin.set", Detail: strconv.FormatInt(id, 10), OK: true})
	if prev != id {
		// A new owner must not inherit the old owner's sessions or factors' trust.
		a.sessions.RevokeAll()
		a.terms.KillAll()
		_ = a.store.UpdateSecrets(func(s *config.Secrets) error { s.BiometricHash = ""; return nil })
		a.FactorsChanged()
	}
	a.restartIfEnabled()
	return a.Status(), nil
}

func (a *App) restartIfEnabled() {
	a.life.Lock()
	defer a.life.Unlock()
	a.mu.Lock()
	on := a.enabled
	a.mu.Unlock()
	if on {
		a.startBot()
		if err := a.startWeb(); err != nil {
			a.log.Error("web server failed", "err", err)
		}
	} else if a.configured() && a.store.Get().Autostart {
		_ = a.enableLocked(audit.SourcePanel)
	}
	a.Changed()
}

func (a *App) restartWebIfEnabled() error {
	a.life.Lock()
	defer a.life.Unlock()
	a.mu.Lock()
	on := a.enabled
	a.mu.Unlock()
	if !on {
		return nil
	}
	return a.startWeb()
}

func (a *App) setOption(args setArgs) (any, error) {
	var restartWeb bool
	// Read before Update, which holds the store's lock.
	pinSet := a.store.Secrets().PinHash != ""
	_, err := a.store.Update(func(c *config.Config) error {
		var b bool
		var s string
		switch args.Key {
		case "autostart", "notify_local_sessions", "notify_local_capture", "chat_shell", "chat_controls", "alerts_online", "alerts_unauthorized":
			if err := json.Unmarshal(args.Value, &b); err != nil {
				return errors.New("expected true or false")
			}
		default:
			if err := json.Unmarshal(args.Value, &s); err != nil {
				return errors.New("expected a string")
			}
		}
		switch args.Key {
		case "autostart":
			c.Autostart = b
		case "notify_local_sessions":
			c.Privacy.NotifyLocalSessions = b
		case "notify_local_capture":
			c.Privacy.NotifyLocalCapture = b
		case "chat_shell":
			c.Security.AllowShellInChat = b
		case "chat_controls":
			// The chat can only be unlocked with a PIN (not Face ID).
			if b && !c.Security.ChatControls && !pinSet {
				return i18n.Err("err.chat_needs_pin")
			}
			c.Security.ChatControls = b
		case "alerts_online":
			c.Alerts.Online = b
		case "alerts_unauthorized":
			c.Alerts.Unauthorized = b
		case "language":
			if !i18n.Supported(s) {
				return errors.New("language must be ru or en")
			}
			c.Language = s
		case "tunnel_provider":
			if s != config.TunnelCloudflared && s != config.TunnelManual && s != config.TunnelNone {
				return errors.New("provider must be cloudflared, manual or none")
			}
			if s == config.TunnelManual && c.Tunnel.PublicURL == "" {
				return errors.New("set public_url first")
			}
			c.Tunnel.Provider = s
			restartWeb = true
		case "public_url":
			c.Tunnel.PublicURL = strings.TrimRight(strings.TrimSpace(s), "/")
			restartWeb = c.Tunnel.Provider == config.TunnelManual
		case "listen_addr":
			if _, _, err := net.SplitHostPort(s); err != nil {
				return errors.New("listen_addr must look like 127.0.0.1:8765")
			}
			c.Tunnel.ListenAddr = s
			restartWeb = true
		default:
			return fmt.Errorf("unknown setting %q", args.Key)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "settings." + args.Key, OK: true})
	if restartWeb {
		if err := a.restartWebIfEnabled(); err != nil {
			return nil, err
		}
	}
	a.applyConfig()
	return a.Status(), nil
}

// FactorsChanged locks the chat again and refreshes the bot's command menu.
func (a *App) FactorsChanged() {
	a.mu.Lock()
	b := a.bot
	a.mu.Unlock()
	if b != nil {
		b.Lock()
		b.RefreshMenu()
	}
	a.Changed()
}

// applyConfig pushes settings that live in running components.
func (a *App) applyConfig() {
	cfg := a.store.Get()
	a.sessions.SetLimits(time.Duration(cfg.Security.SessionIdleMinutes)*time.Minute, time.Duration(cfg.Security.SessionMaxHours)*time.Hour)
	a.terms.SetLimits(cfg.Shell.MaxTerminals, cfg.Shell.TerminalShell)
	a.mu.Lock()
	b := a.bot
	a.mu.Unlock()
	if b != nil {
		b.RefreshMenu()
	}
	go a.syncClaude() // stopping the old one can take a few seconds
	a.Changed()
}

// SettingsChanged implements core.Host.
func (a *App) SettingsChanged() { a.applyConfig() }

// Lang implements core.Host.
func (a *App) Lang() string { return a.store.Get().Language }

func (a *App) selfTest(ctx context.Context) (any, error) {
	cfg := a.store.Get()
	sec := a.store.Secrets()
	if sec.BotToken == "" || cfg.AdminID == 0 {
		return nil, errors.New("set the bot token and your Telegram ID first")
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := tg.New(sec.BotToken, cfg.TelegramAPI)
	me, err := c.GetMe(cctx)
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	_, err = c.SendMessage(cctx, cfg.AdminID, "✅ <b>Omaremote</b> → <b>"+htmlEsc(host)+"</b>\n"+htmlEsc(i18n.T(a.Lang(), "done")), tg.SendOpts{})
	if err != nil {
		var ae *tg.APIError
		if errors.As(err, &ae) && (ae.Code == 400 || ae.Code == 403) {
			return nil, fmt.Errorf("Telegram could not deliver to %d: open @%s and press Start first", cfg.AdminID, me.Username)
		}
		return nil, err
	}
	a.auditLog.Add(audit.Entry{Source: audit.SourcePanel, Action: "test", Detail: "@" + me.Username, OK: true})
	return map[string]string{"username": me.Username}, nil
}
