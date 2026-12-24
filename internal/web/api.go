package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/clipboard"
	"omaremote/internal/config"
	"omaremote/internal/desktop"
	"omaremote/internal/hypr"
	"omaremote/internal/i18n"
	"omaremote/internal/media"
	"omaremote/internal/omarchy"
	"omaremote/internal/power"
	"omaremote/internal/screen"
	"omaremote/internal/shellexec"
	"omaremote/internal/sysinfo"
)

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	st := s.host.Status()
	st.WebAppURL = "" // the page already knows where it is
	writeJSON(w, http.StatusOK, st)
}

type systemResponse struct {
	sysinfo.Snapshot
	Volume       media.Volume     `json:"volume"`
	Brightness   media.Brightness `json:"brightness"`
	ActiveWindow *hypr.Client     `json:"active_window,omitempty"`
	Pending      *power.Pending   `json:"pending_power"`
	Encrypted    bool             `json:"disk_encrypted"`
	CanHibernate bool             `json:"can_hibernate"`
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	resp := systemResponse{
		Snapshot:     s.host.Sys().Snapshot(ctx),
		Volume:       media.GetVolume(ctx),
		Brightness:   media.GetBrightness(ctx),
		Pending:      s.host.Power().Pending(),
		Encrypted:    power.DiskEncrypted(),
		CanHibernate: power.CanHibernate(),
	}
	resp.ActiveWindow, _ = hypr.ActiveWindow(ctx)
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 150
	}
	writeJSON(w, http.StatusOK, s.host.Sys().Processes(r.Context(), r.URL.Query().Get("sort"), limit))
}

func (s *Server) handleKill(w http.ResponseWriter, r *http.Request) {
	pid, err := strconv.Atoi(r.PathValue("pid"))
	if err != nil {
		s.fail(w, i18n.Err("err.invalid_pid"))
		return
	}
	var req struct {
		Force bool `json:"force"`
	}
	_ = readJSON(r, &req)
	err = sysinfo.Kill(pid, req.Force)
	s.audit("kill", fmt.Sprintf("%d force=%v", pid, req.Force), err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMonitors(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, screen.MonitorNames(r.Context()))
}

func captureOpts(q url.Values) (screen.Target, screen.Options) {
	t := screen.Target{Output: q.Get("output"), Window: q.Get("window") == "1"}
	o := screen.Options{JPEG: q.Get("format") != "png"}
	o.Quality, _ = strconv.Atoi(q.Get("quality"))
	if sc, err := strconv.ParseFloat(q.Get("scale"), 64); err == nil {
		o.Scale = sc
	}
	return t, o
}

func (s *Server) handleScreenshot(w http.ResponseWriter, r *http.Request) {
	t, o := captureOpts(r.URL.Query())
	data, err := screen.Capture(r.Context(), t, o)
	s.audit("screenshot", t.Output, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	if s.host.Config().Privacy.NotifyLocalCapture {
		desktop.Notify("Omaremote", s.t("local.screenshot"), false)
	}
	ct := "image/jpeg"
	if !o.JPEG {
		ct = "image/png"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) handleScreenshotTelegram(w http.ResponseWriter, r *http.Request) {
	n := s.host.Notifier()
	if n == nil {
		s.fail(w, i18n.Err("err.bot_down"))
		return
	}
	t, _ := captureOpts(r.URL.Query())
	data, err := screen.Capture(r.Context(), t, screen.Options{})
	if err == nil {
		name := "screenshot-" + time.Now().Format("20060102-150405") + ".png"
		err = n.SendPhoto(data, name, "📸 "+time.Now().Format("15:04:05"))
		if err != nil {
			err = n.SendFile(writeTemp(data, name), "📸")
		}
	}
	s.audit("screenshot.telegram", t.Output, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeTemp(data []byte, name string) string {
	dir, _ := os.MkdirTemp("", "omaremote-")
	p := dir + "/" + name
	_ = os.WriteFile(p, data, 0o600)
	go func() { time.Sleep(10 * time.Minute); os.RemoveAll(dir) }()
	return p
}

func (s *Server) handlePower(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		Delay  int    `json:"delay_seconds"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	if !power.Valid(req.Action) {
		s.fail(w, errors.New("unknown action"))
		return
	}
	if power.Destructive(req.Action) || req.Action == power.Suspend || req.Action == power.Hibernate {
		if !s.elevated(session(r)) {
			writeErr(w, http.StatusForbidden, "elevation_required", s.t("err.confirm"))
			return
		}
	}
	if req.Delay < 0 || req.Delay > 7*24*3600 {
		s.fail(w, errors.New("delay must be between 1 second and 7 days"))
		return
	}
	if req.Delay > 0 {
		p, err := s.host.Power().Schedule(req.Action, time.Duration(req.Delay)*time.Second)
		s.audit("power.schedule", fmt.Sprintf("%s in %ds", req.Action, req.Delay), err)
		if err != nil {
			s.fail(w, err)
			return
		}
		lang := s.host.Lang()
		desktop.Notify("Omaremote", i18n.T(lang, "local.power_scheduled", i18n.T(lang, "power."+req.Action), p.At.Format("15:04")), true)
		writeJSON(w, http.StatusOK, p)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	// Run after replying, so the phone hears back before the machine goes away.
	go func() {
		time.Sleep(500 * time.Millisecond)
		err := s.host.Power().Run(context.Background(), req.Action)
		s.audit("power."+req.Action, "", err)
	}()
}

func (s *Server) handlePowerCancel(w http.ResponseWriter, r *http.Request) {
	ok := s.host.Power().Cancel()
	s.audit("power.cancel", "", nil)
	if ok {
		desktop.Notify("Omaremote", s.t("local.power_cancelled"), false)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": ok})
}

func (s *Server) handleExec(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Command string `json:"command"`
		Cwd     string `json:"cwd"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.Command) == "" {
		s.fail(w, i18n.Err("err.command_required"))
		return
	}
	cfg := s.host.Config()
	cwd := config.ExpandHome(req.Cwd)
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	res := s.runJob(w, cfg.Shell.ExecShell, cwd, req.Command, time.Duration(cfg.Shell.TimeoutSeconds)*time.Second)
	s.audit("exec", req.Command, jobErr(res))
	_ = json.NewEncoder(w).Encode(res)
}

// jobKeepAlive is shorter than the 100 s after which Cloudflare gives up on a
// silent response; tests shorten it.
var jobKeepAlive = 25 * time.Second

// runJob runs a command and waits for it. Meanwhile it starts the JSON answer
// and adds a space (which JSON ignores) now and then, so the tunnel does not
// cut a long command off. The caller writes the result as JSON to w.
func (s *Server) runJob(w http.ResponseWriter, shell, cwd, command string, timeout time.Duration) shellexec.Result {
	done := make(chan shellexec.Result, 1)
	s.host.Jobs().Start(shell, cwd, command, timeout, func(r shellexec.Result) { done <- r })
	s.host.Changed()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	t := time.NewTicker(jobKeepAlive)
	defer t.Stop()
	for {
		select {
		case res := <-done:
			s.host.Changed()
			return res
		case <-t.C:
			_, _ = w.Write([]byte(" "))
			_ = http.NewResponseController(w).Flush()
		}
	}
}

func jobErr(r shellexec.Result) error {
	if r.ExitCode != 0 || r.TimedOut || r.Err != "" {
		return fmt.Errorf("exit %d", r.ExitCode)
	}
	return nil
}

func (s *Server) handleTerminals(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Terminals().List())
}

// handleClaude describes the kept Claude session. Its terminal is reached like
// any other (ws/terminal/{id}); deleting it makes the daemon start a new one.
func (s *Server) handleClaude(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Claude())
}

func (s *Server) handleClaudeAnswer(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"text": s.host.ClaudeAnswer()})
}

func (s *Server) handleClaudeRestart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Fresh bool `json:"fresh"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	s.host.RestartClaude(audit.SourceWebApp, req.Fresh)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTerminalCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	}
	_ = readJSON(r, &req)
	sess, err := s.host.Terminals().Create(req.Cols, req.Rows)
	s.audit("terminal.create", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	if s.host.Config().Privacy.NotifyLocalSessions {
		desktop.Notify("Omaremote", s.t("local.session"), true)
	}
	writeJSON(w, http.StatusOK, sess.Info())
}

func (s *Server) handleTerminalDelete(w http.ResponseWriter, r *http.Request) {
	ok := s.host.Terminals().Kill(r.PathValue("id"))
	s.audit("terminal.close", r.PathValue("id"), nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
}

func (s *Server) handleClipboardGet(w http.ResponseWriter, r *http.Request) {
	c, err := clipboard.Get(r.Context())
	s.audit("clipboard.get", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	resp := map[string]any{"empty": c.Empty, "mime_type": c.MimeType, "text": c.Text}
	if c.Image != nil {
		resp["image"] = "data:" + c.MimeType + ";base64," + base64.StdEncoding.EncodeToString(c.Image)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleClipboardSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	err := clipboard.SetText(r.Context(), req.Text)
	s.audit("clipboard.set", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	players, _ := media.Players(ctx)
	if players == nil {
		players = []media.Player{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"volume": media.GetVolume(ctx), "brightness": media.GetBrightness(ctx), "players": players,
	})
}

func (s *Server) handleMediaAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		Value  int    `json:"value"`
		Bus    string `json:"bus"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	ctx := r.Context()
	var err error
	switch req.Action {
	case "volume":
		err = media.SetVolume(ctx, req.Value)
	case "mute":
		err = media.SetMute(ctx, false, true)
	case "brightness":
		err = media.SetBrightness(ctx, req.Value)
	case "play-pause", "next", "previous", "stop":
		err = media.PlayerAction(ctx, req.Bus, req.Action)
	default:
		err = errors.New("unknown action")
	}
	s.audit("media."+req.Action, strconv.Itoa(req.Value), err)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.handleMedia(w, r)
}

func (s *Server) handleWindows(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cs, err := hypr.Clients(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	ws, _ := hypr.Workspaces(ctx)
	ms, _ := hypr.Monitors(ctx)
	active, _ := hypr.ActiveWindow(ctx)
	activeAddr := ""
	if active != nil {
		activeAddr = active.Address
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": cs, "workspaces": ws, "monitors": ms, "active": activeAddr})
}

func (s *Server) handleWindowAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action    string `json:"action"`
		Address   string `json:"address"`
		Workspace int    `json:"workspace"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	ctx := r.Context()
	var err error
	switch req.Action {
	case "focus":
		err = hypr.FocusWindow(ctx, req.Address)
	case "close":
		err = hypr.CloseWindow(ctx, req.Address)
	case "kill":
		if !s.elevated(session(r)) {
			writeErr(w, http.StatusForbidden, "elevation_required", s.t("err.confirm"))
			return
		}
		err = hypr.KillWindow(ctx, req.Address)
	case "workspace":
		err = hypr.SwitchWorkspace(ctx, req.Workspace)
	default:
		err = errors.New("unknown action")
	}
	s.audit("window."+req.Action, req.Address, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	time.Sleep(150 * time.Millisecond)
	s.handleWindows(w, r)
}

func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Command string `json:"command"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	err := hypr.Exec(r.Context(), req.Command)
	s.audit("launch", req.Command, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleNotify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.Body) == "" {
		s.fail(w, i18n.Err("err.message_required"))
		return
	}
	if req.Title == "" {
		req.Title = s.t("notify.title")
	}
	desktop.Notify(trim(req.Title, 120), trim(req.Body, 2000), false)
	s.audit("notify", trim(req.Body, 80), nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// trim keeps at most n bytes without cutting a letter in half: notify-send
// refuses text that is not valid UTF-8.
func trim(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		s.fail(w, i18n.Err("err.http_only"))
		return
	}
	err = desktop.Start("xdg-open", u.String())
	s.audit("open", u.String(), err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleOmarchy(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, omarchy.Get(r.Context()))
}

func (s *Server) handleOmarchyAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		On     bool   `json:"on"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	ctx := r.Context()
	var err error
	switch req.Action {
	case "theme":
		err = omarchy.SetTheme(ctx, req.Name)
	case "background":
		err = omarchy.NextBackground(ctx)
	case "toggle":
		err = omarchy.Toggle(ctx, req.Name, req.On)
	case "profile":
		err = omarchy.SetPowerProfile(ctx, req.Name)
	default:
		err = errors.New("unknown action")
	}
	s.audit("omarchy."+req.Action, req.Name, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.handleOmarchy(w, r)
}

func (s *Server) handleMacros(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Config().Macros)
}

func (s *Server) handleMacrosSave(w http.ResponseWriter, r *http.Request) {
	var list []config.Macro
	if err := readJSON(r, &list); err != nil {
		s.fail(w, err)
		return
	}
	if len(list) > 64 {
		s.fail(w, i18n.Err("err.macros_limit", 64))
		return
	}
	_, err := s.host.Store().Update(func(c *config.Config) error { c.Macros = list; return nil })
	s.audit("macros.save", strconv.Itoa(len(list)), err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.host.Config().Macros)
}

func (s *Server) handleMacroRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg := s.host.Config()
	for _, m := range cfg.Macros {
		if m.ID == id {
			home, _ := os.UserHomeDir()
			res := s.runJob(w, cfg.Shell.ExecShell, home, m.Command, time.Duration(cfg.Shell.TimeoutSeconds)*time.Second)
			s.audit("macro", m.ID, jobErr(res))
			_ = json.NewEncoder(w).Encode(res)
			return
		}
	}
	writeErr(w, http.StatusNotFound, "not_found", s.t("err.macro_not_found"))
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 || n > 500 {
		n = 100
	}
	writeJSON(w, http.StatusOK, s.host.Audit().Recent(n))
}

// settingsDTO is what the WebApp may read and change.
type settingsDTO struct {
	Language   string               `json:"language"` // ru or en
	Alerts     config.AlertsConfig  `json:"alerts"`
	Privacy    config.PrivacyConfig `json:"privacy"`
	Timeout    int                  `json:"shell_timeout"`
	ChatShell  bool                 `json:"chat_shell"`
	ChatCtl    bool                 `json:"chat_controls"`
	UploadDir  string               `json:"upload_dir"`
	RecordSec  int                  `json:"record_seconds"`
	ShowHidden bool                 `json:"show_hidden"`
	Elevation  int                  `json:"elevation_minutes"`
	// Pointers: a Mini App page from before an update does not send them.
	Claude    *bool   `json:"claude_enabled"`
	ClaudeDir *string `json:"claude_dir"`
	ClaudeMsg *bool   `json:"claude_notify"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	c := s.host.Config()
	notify := !c.Claude.NoNotify
	writeJSON(w, http.StatusOK, settingsDTO{
		Language: c.Language, Alerts: c.Alerts, Privacy: c.Privacy, Timeout: c.Shell.TimeoutSeconds,
		ChatShell: c.Security.AllowShellInChat, ChatCtl: c.Security.ChatControls, UploadDir: c.Files.UploadDir, RecordSec: c.Files.RecordSeconds,
		ShowHidden: c.Files.ShowHidden, Elevation: c.Security.ElevationMinutes,
		Claude: &c.Claude.Enabled, ClaudeDir: &c.Claude.Dir, ClaudeMsg: &notify,
	})
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !s.elevated(session(r)) {
		writeErr(w, http.StatusForbidden, "elevation_required", s.t("err.confirm"))
		return
	}
	var d settingsDTO
	if err := readJSON(r, &d); err != nil {
		s.fail(w, err)
		return
	}
	// Read before Update, which holds the store's lock.
	pinSet := s.host.Store().Secrets().PinHash != ""
	_, err := s.host.Store().Update(func(c *config.Config) error {
		if !i18n.Supported(d.Language) {
			return i18n.Err("err.bad_language")
		}
		c.Language = d.Language
		c.Alerts = d.Alerts
		c.Privacy = d.Privacy
		c.Shell.TimeoutSeconds = d.Timeout
		c.Security.AllowShellInChat = d.ChatShell
		// The chat can only be unlocked with a PIN (not Face ID).
		if d.ChatCtl && !c.Security.ChatControls && !pinSet {
			return i18n.Err("err.chat_needs_pin")
		}
		c.Security.ChatControls = d.ChatCtl
		c.Files.UploadDir = d.UploadDir
		c.Files.RecordSeconds = d.RecordSec
		c.Files.ShowHidden = d.ShowHidden
		c.Security.ElevationMinutes = d.Elevation
		if d.Claude != nil {
			c.Claude.Enabled = *d.Claude
		}
		if d.ClaudeDir != nil {
			c.Claude.Dir = strings.TrimSpace(*d.ClaudeDir)
		}
		if d.ClaudeMsg != nil {
			c.Claude.NoNotify = !*d.ClaudeMsg
		}
		return nil
	})
	s.audit("settings.save", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.host.SettingsChanged()
	s.handleSettings(w, r)
}

func (s *Server) handleCamera(w http.ResponseWriter, r *http.Request) {
	data, err := screen.CameraPhoto(r.Context(), s.host.Config().Files.CameraDevice)
	s.audit("camera", "", err)
	if err != nil {
		s.fail(w, err)
		return
	}
	if s.host.Config().Privacy.NotifyLocalCapture {
		desktop.Notify("Omaremote", s.t("local.camera"), false)
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(data)
}

// handleRecord records in the background and delivers the video to the chat.
func (s *Server) handleRecord(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Seconds int    `json:"seconds"`
		Output  string `json:"output"`
		Audio   bool   `json:"audio"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	n := s.host.Notifier()
	if n == nil {
		s.fail(w, i18n.Err("err.bot_down"))
		return
	}
	if s.host.Recorder().Busy() {
		s.fail(w, i18n.Err("err.recording_running"))
		return
	}
	if req.Seconds < 1 || req.Seconds > 300 {
		req.Seconds = s.host.Config().Files.RecordSeconds
	}
	lang := s.host.Lang()
	if s.host.Config().Privacy.NotifyLocalCapture {
		desktop.Notify("Omaremote", i18n.T(lang, "local.recording", req.Seconds), false)
	}
	go func() {
		path, err := s.host.Recorder().Record(context.Background(), req.Output, req.Seconds, req.Audio)
		s.audit("record", fmt.Sprintf("%ds", req.Seconds), err)
		if err != nil {
			_ = n.SendText("⚠️ " + err.Error())
			return
		}
		defer os.Remove(path)
		if err := n.SendVideo(path, fmt.Sprintf("🎥 %ds · %s", req.Seconds, time.Now().Format("15:04"))); err != nil {
			_ = n.SendText("⚠️ " + err.Error())
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "seconds": req.Seconds})
}

func (s *Server) handlePanic(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.host.Panic("webapp")
	}()
}
