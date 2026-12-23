package bot

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"omaremote/internal/clipboard"
	"omaremote/internal/config"
	"omaremote/internal/desktop"
	"omaremote/internal/files"
	"omaremote/internal/hypr"
	"omaremote/internal/i18n"
	"omaremote/internal/media"
	"omaremote/internal/omarchy"
	"omaremote/internal/power"
	"omaremote/internal/screen"
	"omaremote/internal/shellexec"
	"omaremote/internal/sysinfo"
	"omaremote/internal/tg"
)

func (b *Bot) commands() []tg.BotCommand {
	if !b.chatReady() {
		return []tg.BotCommand{{Command: "start", Description: b.t("cmd.start")}}
	}
	names := []string{"menu", "status", "ss", "sh", "power", "cam", "rec", "clip", "ps", "ls", "get", "windows", "media", "omarchy", "macros", "notify", "open", "app", "log", "settings", "panic", "help"}
	out := make([]tg.BotCommand, 0, len(names))
	for _, n := range names {
		out = append(out, tg.BotCommand{Command: n, Description: b.t("cmd." + n)})
	}
	return out
}

func btn(text, data string) tg.InlineButton { return tg.InlineButton{Text: text, CallbackData: data} }

func kb(rows ...[]tg.InlineButton) *tg.InlineKeyboard {
	return &tg.InlineKeyboard{InlineKeyboard: rows}
}

func row(bs ...tg.InlineButton) []tg.InlineButton { return bs }

func (b *Bot) mainMenu() *tg.InlineKeyboard {
	rows := [][]tg.InlineButton{
		row(btn(b.t("btn.screenshot"), "ss:all"), btn(b.t("btn.status"), "st")),
		row(btn(b.t("btn.power"), "menu:power"), btn(b.t("btn.media"), "menu:media")),
		row(btn(b.t("btn.camera"), "cam"), btn(b.t("btn.record"), "menu:rec")),
		row(btn(b.t("btn.windows"), "win"), btn(b.t("btn.clipboard"), "clip")),
		row(btn(b.t("btn.macros"), "mac"), btn(b.t("btn.shell"), "sh:on")),
		row(btn(b.t("btn.omarchy"), "menu:omarchy"), btn(b.t("btn.processes"), "ps:cpu")),
		row(btn(b.t("btn.log"), "log"), btn(b.t("btn.settings"), "menu:settings")),
	}
	if u := b.host.WebAppURL(); u != "" {
		rows = append(rows, row(tg.InlineButton{Text: b.t("btn.webapp"), WebApp: &tg.WebAppInfo{URL: u}}))
	}
	rows = append(rows, row(btn(b.t("btn.panic"), "panic")))
	return kb(rows...)
}

func (b *Bot) replyKeyboard() *tg.ReplyKeyboard {
	return &tg.ReplyKeyboard{
		Keyboard: [][]tg.KeyboardButton{
			{{Text: b.t("kb.screenshot")}, {Text: b.t("kb.status")}},
			{{Text: b.t("kb.power")}, {Text: b.t("kb.menu")}},
		},
		ResizeKeyboard: true,
		IsPersistent:   true,
	}
}

// onMessage routes a message from the admin.
func (b *Bot) onMessage(ctx context.Context, m *tg.Message) {
	if !b.chatReady() {
		text := strings.TrimSpace(m.Text)
		cmd, _ := cmdArgs(text)
		if b.chatControls() {
			b.reply(ctx, b.t("chat.need_pin"))
		}
		b.openPanel(ctx, cmd == "start" || fromOldKeyboard(text))
		return
	}
	if b.checkPIN(ctx, m) {
		return
	}
	text := strings.TrimSpace(m.Text)
	if b.needsPIN() {
		// Shell mode lasts only while the chat is unlocked.
		b.mu.Lock()
		b.shellMode = false
		b.mu.Unlock()
		// Digits sent while the chat is locked are a PIN attempt, even with
		// nothing waiting for one: deleted at once and never run.
		if looksLikePIN(text) {
			b.mu.Lock()
			b.awaitPIN = &pendingAction{run: func(context.Context) {}, expires: time.Now().Add(time.Minute)}
			b.mu.Unlock()
			b.checkPIN(ctx, m)
			return
		}
	}
	// The menu and help only show buttons; everything else waits until the
	// chat is unlocked with the PIN.
	if cmd, _ := cmdArgs(text); cmd == "start" || cmd == "menu" || cmd == "help" {
		b.chatMessage(ctx, m)
		return
	}
	b.guard(ctx, "", func(ctx context.Context) { b.chatMessage(ctx, m) })
}

// looksLikePIN reports whether text has the shape of a PIN (4 to 12 digits).
func looksLikePIN(text string) bool {
	if len(text) < 4 || len(text) > 12 {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// chatMessage runs a message in the unlocked chat.
func (b *Bot) chatMessage(ctx context.Context, m *tg.Message) {
	switch {
	case m.Document != nil:
		b.saveUpload(ctx, m.Document.FileID, m.Document.FileName, m.Document.FileSize)
		return
	case m.Video != nil:
		b.saveUpload(ctx, m.Video.FileID, nameOr(m.Video.FileName, "video.mp4"), m.Video.FileSize)
		return
	case m.Audio != nil:
		b.saveUpload(ctx, m.Audio.FileID, nameOr(m.Audio.FileName, "audio.mp3"), m.Audio.FileSize)
		return
	case m.Voice != nil:
		b.saveUpload(ctx, m.Voice.FileID, "voice.ogg", m.Voice.FileSize)
		return
	case len(m.Photo) > 0:
		p := m.Photo[len(m.Photo)-1]
		b.saveUpload(ctx, p.FileID, "photo.jpg", p.FileSize)
		return
	}
	text := strings.TrimSpace(m.Text)
	if text == "" {
		return
	}
	cmd, args := cmdArgs(text)
	if cmd == "" {
		switch text {
		case b.t("kb.screenshot"):
			b.screenshot(ctx, screen.Target{})
			return
		case b.t("kb.status"):
			b.status(ctx, 0)
			return
		case b.t("kb.power"):
			b.powerMenu(ctx, 0)
			return
		case b.t("kb.menu"):
			b.menu(ctx)
			return
		}
		b.mu.Lock()
		shell := b.shellMode
		b.mu.Unlock()
		if shell {
			b.guard(ctx, b.t("label.shell"), func(ctx context.Context) { b.runCommand(ctx, text) })
			return
		}
		b.reply(ctx, b.t("hint.unknown_text"))
		return
	}
	b.command(ctx, cmd, args)
}

func nameOr(n, def string) string {
	if n == "" {
		return def
	}
	return n
}

func (b *Bot) command(ctx context.Context, cmd, args string) {
	switch cmd {
	case "start", "menu":
		b.welcome(ctx, cmd == "start")
	case "help":
		b.reply(ctx, b.t("help"))
	case "status":
		b.status(ctx, 0)
	case "ss", "screenshot":
		t := screen.Target{}
		switch strings.ToLower(args) {
		case "", "all":
		case "w", "win", "window":
			t.Window = true
		default:
			t.Output = args
		}
		b.screenshot(ctx, t)
	case "sh", "shell":
		if !b.host.Config().Security.AllowShellInChat {
			b.reply(ctx, b.t("shell.disabled"))
			return
		}
		if args == "" {
			b.guard(ctx, b.t("label.shell"), func(ctx context.Context) { b.setShellMode(ctx, true) })
			return
		}
		b.guard(ctx, b.t("label.shell"), func(ctx context.Context) { b.runCommand(ctx, args) })
	case "exit":
		b.setShellMode(ctx, false)
	case "power":
		b.powerMenu(ctx, 0)
	case "shutdown", "reboot", "logout", "suspend", "hibernate":
		if args != "" {
			d, err := power.ParseDelay(args)
			if err != nil {
				b.fail(ctx, err)
				return
			}
			if d > 0 {
				b.guard(ctx, b.t("power."+cmd), func(ctx context.Context) { b.schedulePower(ctx, cmd, d, 0) })
				return
			}
		}
		b.askPower(ctx, cmd, 0)
	case "lock":
		b.doPower(ctx, power.Lock, 0)
	case "cancel":
		b.cancelPower(ctx, 0)
	case "cam", "camera":
		b.guard(ctx, b.t("label.camera"), b.camera)
	case "rec", "record":
		secs := b.host.Config().Files.RecordSeconds
		if args != "" {
			n, err := strconv.Atoi(strings.TrimSuffix(args, "s"))
			if err != nil || n < 1 || n > 300 {
				b.reply(ctx, b.t("rec.bad_duration"))
				return
			}
			secs = n
		}
		go b.record(context.WithoutCancel(ctx), secs)
	case "clip", "clipboard":
		if args != "" {
			err := clipboard.SetText(ctx, args)
			b.audit("clipboard.set", trimTo(args, 80), err)
			if err != nil {
				b.fail(ctx, err)
				return
			}
			b.reply(ctx, b.t("clip.set"))
			return
		}
		b.guard(ctx, b.t("label.clipboard"), b.clipboardGet)
	case "notify":
		if args == "" {
			b.reply(ctx, b.t("notify.usage"))
			return
		}
		desktop.Notify(b.t("notify.title"), args, false)
		b.audit("notify", trimTo(args, 80), nil)
		b.reply(ctx, b.t("notify.sent"))
	case "open":
		b.openURL(ctx, args)
	case "ps", "top":
		b.processes(ctx, "cpu", 0)
	case "kill":
		pid, err := strconv.Atoi(args)
		if err != nil || pid <= 1 {
			b.reply(ctx, b.t("ps.kill_usage"))
			return
		}
		b.askKill(ctx, pid, false)
	case "ls":
		b.guard(ctx, b.t("label.files"), func(ctx context.Context) { b.listDir(ctx, args) })
	case "get":
		if args == "" {
			b.reply(ctx, b.t("files.get_usage"))
			return
		}
		b.guard(ctx, b.t("label.files"), func(ctx context.Context) { b.getFile(ctx, args) })
	case "windows", "win":
		b.windows(ctx, 0)
	case "ws":
		n, err := strconv.Atoi(args)
		if err != nil {
			b.reply(ctx, b.t("ws.usage"))
			return
		}
		err = hypr.SwitchWorkspace(ctx, n)
		b.audit("workspace", args, err)
		b.okOrFail(ctx, err, b.t("done"))
	case "run":
		if args == "" {
			b.reply(ctx, b.t("run.usage"))
			return
		}
		b.guard(ctx, b.t("label.run"), func(ctx context.Context) {
			err := hypr.Exec(ctx, args)
			b.audit("run", args, err)
			b.okOrFail(ctx, err, b.t("run.started", esc(args)))
		})
	case "vol", "volume":
		b.volume(ctx, args)
	case "bright", "brightness":
		b.brightness(ctx, args)
	case "media":
		b.mediaMenu(ctx, 0)
	case "omarchy", "theme":
		b.omarchyMenu(ctx, 0)
	case "awake":
		st := omarchy.Get(ctx)
		err := omarchy.Toggle(ctx, "stay_awake", !st.StayAwake)
		b.audit("stay_awake", strconv.FormatBool(!st.StayAwake), err)
		if err == nil {
			key := "awake.off"
			if !st.StayAwake {
				key = "awake.on"
			}
			b.reply(ctx, b.t(key))
		} else {
			b.fail(ctx, err)
		}
	case "macros", "m":
		b.macros(ctx, 0)
	case "app", "webapp":
		b.webapp(ctx)
	case "log":
		b.showLog(ctx, 0)
	case "settings":
		b.settings(ctx, 0)
	case "lang":
		b.setLanguage(ctx, args, 0)
	case "panic":
		b.askPanic(ctx)
	default:
		b.reply(ctx, b.t("hint.unknown_cmd"))
	}
}

func (b *Bot) okOrFail(ctx context.Context, err error, ok string) {
	if err != nil {
		b.fail(ctx, err)
		return
	}
	b.reply(ctx, ok)
}

// --- welcome & status ---------------------------------------------------------

func (b *Bot) welcome(ctx context.Context, first bool) {
	if first {
		host, _ := os.Hostname()
		b.reply(ctx, b.t("welcome", esc(host)), b.replyKeyboard())
	}
	b.menu(ctx)
}

func (b *Bot) menu(ctx context.Context) {
	b.reply(ctx, b.t("menu.title"), b.mainMenu())
}

func (b *Bot) statusText(ctx context.Context) string {
	s := b.host.Sys().Snapshot(ctx)
	var sb strings.Builder
	fmt.Fprintf(&sb, "🖥 <b>%s</b> · %s\n", esc(s.Hostname), esc(s.OS))
	fmt.Fprintf(&sb, "⏱ %s %s · %s %.2f\n", b.t("st.uptime"), sysinfo.HumanDuration(s.Uptime), b.t("st.load"), s.Load[0])
	cpu := fmt.Sprintf("🧠 CPU %4.1f%% <code>%s</code>", s.CPU.Percent, bar(s.CPU.Percent, 10))
	if t, ok := sysinfo.MaxTemp(s.Temps); ok {
		cpu += fmt.Sprintf(" 🌡 %.0f°C", t.Celsius)
	}
	sb.WriteString(cpu + "\n")
	fmt.Fprintf(&sb, "💾 RAM %s / %s <code>%s</code> %.0f%%\n", sysinfo.HumanBytes(s.Memory.Used), sysinfo.HumanBytes(s.Memory.Total), bar(s.Memory.Percent, 10), s.Memory.Percent)
	for _, d := range s.Disks {
		if len(s.Disks) > 3 && d.Mount != "/" && d.Mount != "/home" {
			continue
		}
		fmt.Fprintf(&sb, "🗄 %s %s / %s (%.0f%%)\n", esc(d.Mount), sysinfo.HumanBytes(d.Used), sysinfo.HumanBytes(d.Total), d.Percent)
	}
	if bt := s.Battery; bt != nil {
		icon := "🔋"
		if bt.Plugged {
			icon = "🔌"
		}
		line := fmt.Sprintf("%s %d%% · %s", icon, bt.Percent, esc(bt.Status))
		if bt.TimeLeft != "" {
			line += " · " + bt.TimeLeft
		}
		sb.WriteString(line + "\n")
	}
	fmt.Fprintf(&sb, "🌐 ↓ %s/s ↑ %s/s", sysinfo.HumanBytes(uint64(s.Network.RxRate)), sysinfo.HumanBytes(uint64(s.Network.TxRate)))
	for _, i := range s.Network.Interfaces {
		if len(i.Addrs) > 0 {
			fmt.Fprintf(&sb, " · %s %s", esc(i.Name), esc(i.Addrs[0]))
			break
		}
	}
	sb.WriteString("\n")
	v := media.GetVolume(ctx)
	br := media.GetBrightness(ctx)
	var extras []string
	if v.Available {
		mute := ""
		if v.Muted {
			mute = " 🔇"
		}
		extras = append(extras, fmt.Sprintf("🔊 %d%%%s", v.Percent, mute))
	}
	if br.Available {
		extras = append(extras, fmt.Sprintf("☀️ %d%%", br.Percent))
	}
	if w, err := hypr.ActiveWindow(ctx); err == nil && w != nil {
		extras = append(extras, "🪟 "+esc(trimTo(w.Class, 24)))
	}
	if len(extras) > 0 {
		sb.WriteString(strings.Join(extras, " · ") + "\n")
	}
	if p := b.host.Power().Pending(); p != nil {
		sb.WriteString(b.t("st.pending", b.t("power."+p.Action), p.At.Format("15:04")) + "\n")
	}
	st := b.host.Status()
	if st.Terminals > 0 || st.Sessions > 0 {
		sb.WriteString(b.t("st.sessions", st.Sessions, st.Terminals) + "\n")
	}
	return sb.String()
}

func (b *Bot) status(ctx context.Context, editID int) {
	text := b.statusText(ctx)
	markup := kb(row(btn(b.t("btn.refresh"), "st:r"), btn(b.t("btn.screenshot"), "ss:all")), row(btn(b.t("btn.back"), "menu:main")))
	if editID != 0 {
		_ = b.c.EditMessageText(ctx, b.admin, editID, text, tg.SendOpts{Markup: markup})
		return
	}
	b.reply(ctx, text, markup)
}

// --- screenshots ----------------------------------------------------------------

func (b *Bot) screenshot(ctx context.Context, t screen.Target) {
	_ = b.c.SendChatAction(ctx, b.admin, "upload_photo")
	data, err := screen.Capture(ctx, t, screen.Options{})
	label := b.t("ss.all")
	switch {
	case t.Window:
		label = b.t("ss.window")
	case t.Output != "":
		label = t.Output
	}
	b.audit("screenshot", label, err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	if b.host.Config().Privacy.NotifyLocalCapture {
		desktop.Notify("Omaremote", b.t("local.screenshot"), false)
	}
	id := config.RandomHex(4)
	name := "screenshot-" + time.Now().Format("20060102-150405") + ".png"
	b.mu.Lock()
	b.shots[id] = shot{data: data, name: name, expires: time.Now().Add(15 * time.Minute)}
	b.mu.Unlock()
	var rows [][]tg.InlineButton
	var mons []tg.InlineButton
	for _, m := range screen.MonitorNames(ctx) {
		mons = append(mons, btn("🖥 "+m.Name, "ss:m:"+m.Name))
	}
	if len(mons) > 1 {
		rows = append(rows, mons)
	}
	rows = append(rows, row(btn(b.t("btn.window"), "ss:w"), btn(b.t("btn.again"), "ss:all"), btn(b.t("btn.original"), "ss:o:"+id)))
	caption := fmt.Sprintf("📸 %s · %s · %s", esc(label), time.Now().Format("15:04:05"), humanSize(int64(len(data))))
	_, err = b.c.SendFile(ctx, "sendPhoto", b.admin, tg.InputFile{Field: "photo", Name: name, Reader: strings.NewReader(string(data))}, caption, tg.SendOpts{Markup: kb(rows...)})
	if err != nil {
		// Photos have size/aspect limits (very wide multi-monitor shots);
		// fall back to sending the PNG as a document.
		_, err = b.c.SendFile(ctx, "sendDocument", b.admin, tg.InputFile{Field: "document", Name: name, Reader: strings.NewReader(string(data))}, caption, tg.SendOpts{Markup: kb(rows...)})
		if err != nil {
			b.fail(ctx, err)
		}
	}
}

func (b *Bot) sendOriginal(ctx context.Context, id string) {
	b.mu.Lock()
	s, ok := b.shots[id]
	b.mu.Unlock()
	if !ok {
		b.reply(ctx, b.t("ss.expired"))
		return
	}
	_ = b.c.SendChatAction(ctx, b.admin, "upload_document")
	_, err := b.c.SendFile(ctx, "sendDocument", b.admin, tg.InputFile{Field: "document", Name: s.name, Reader: strings.NewReader(string(s.data))}, "", tg.SendOpts{})
	if err != nil {
		b.fail(ctx, err)
	}
}

// --- shell ----------------------------------------------------------------------

func (b *Bot) setShellMode(ctx context.Context, on bool) {
	b.mu.Lock()
	b.shellMode = on
	cwd := b.cwd
	b.mu.Unlock()
	if on {
		b.audit("shell.mode", "on", nil)
		b.reply(ctx, b.t("shell.on", esc(cwd)), kb(row(btn(b.t("btn.exit_shell"), "sh:off"))))
	} else {
		b.reply(ctx, b.t("shell.off"))
	}
}

func (b *Bot) runCommand(ctx context.Context, command string) {
	b.mu.Lock()
	cwd := b.cwd
	b.mu.Unlock()
	if dir, isCd, err := shellexec.ResolveCd(cwd, command); isCd {
		if err != nil {
			b.fail(ctx, err)
			return
		}
		b.mu.Lock()
		b.cwd = dir
		b.mu.Unlock()
		b.reply(ctx, "📁 <code>"+esc(dir)+"</code>")
		return
	}
	cfg := b.host.Config()
	timeout := time.Duration(cfg.Shell.TimeoutSeconds) * time.Second
	done := make(chan shellexec.Result, 1)
	job := b.host.Jobs().Start(cfg.Shell.ExecShell, cwd, command, timeout, func(r shellexec.Result) { done <- r })
	b.host.Changed()
	var placeholder *tg.Message
	var res shellexec.Result
	select {
	case res = <-done:
	case <-time.After(1500 * time.Millisecond):
		placeholder = b.reply(ctx, b.t("shell.running", esc(trimTo(command, 200))), kb(row(btn(b.t("btn.stop"), fmt.Sprintf("job:%d", job.ID)))))
		res = <-done
	}
	b.host.Changed()
	b.audit("shell", command, resErr(res))
	b.sendResult(context.WithoutCancel(ctx), command, res, placeholder)
}

func resErr(r shellexec.Result) error {
	if r.ExitCode != 0 || r.TimedOut || r.Err != "" {
		return fmt.Errorf("exit %d", r.ExitCode)
	}
	return nil
}

const inlineOutput = 3300

func (b *Bot) sendResult(ctx context.Context, command string, r shellexec.Result, placeholder *tg.Message) {
	status := b.t("shell.exit_ok", r.Duration.String())
	switch {
	case r.Cancelled:
		status = b.t("shell.cancelled")
	case r.TimedOut:
		status = b.t("shell.timeout", r.Duration.String())
	case r.Err != "":
		status = "❌ " + esc(r.Err)
	case r.ExitCode != 0:
		status = b.t("shell.exit_fail", r.ExitCode, r.Duration.String())
	}
	out := strings.TrimRight(r.Output, "\n")
	header := "<b>$</b> <code>" + esc(trimTo(command, 300)) + "</code>\n"
	var text string
	attach := false
	switch {
	case out == "":
		text = header + b.t("shell.no_output") + "\n" + status
	case len(out) <= inlineOutput:
		text = header + "<pre>" + esc(out) + "</pre>\n" + status
	default:
		attach = true
		text = header + "<pre>" + esc(tail(out, 1500)) + "</pre>\n" + status + "\n" + b.t("shell.full_attached", humanSize(int64(len(out))))
	}
	if r.Truncated {
		text += "\n" + b.t("shell.truncated")
	}
	if placeholder != nil {
		if err := b.c.EditMessageText(ctx, b.admin, placeholder.MessageID, text, tg.SendOpts{}); err != nil {
			b.reply(ctx, text)
		}
	} else {
		b.reply(ctx, text)
	}
	if attach {
		name := "output-" + time.Now().Format("150405") + ".txt"
		_, err := b.c.SendFile(ctx, "sendDocument", b.admin, tg.InputFile{Field: "document", Name: name, Reader: strings.NewReader(r.Output)}, "", tg.SendOpts{Silent: true})
		if err != nil {
			b.fail(ctx, err)
		}
	}
}

// --- power ----------------------------------------------------------------------

func (b *Bot) powerMenu(ctx context.Context, editID int) {
	rows := [][]tg.InlineButton{
		row(btn(b.t("btn.lock"), "pw:lock"), btn(b.t("btn.suspend"), "pw:suspend")),
		row(btn(b.t("btn.reboot"), "pw:reboot"), btn(b.t("btn.shutdown"), "pw:shutdown")),
	}
	r3 := row(btn(b.t("btn.logout"), "pw:logout"))
	if power.CanHibernate() {
		r3 = append(r3, btn(b.t("btn.hibernate"), "pw:hibernate"))
	}
	rows = append(rows, r3)
	rows = append(rows, row(btn(b.t("btn.off_in", "15m"), "pwd:shutdown:900"), btn(b.t("btn.off_in", "30m"), "pwd:shutdown:1800"), btn(b.t("btn.off_in", "1h"), "pwd:shutdown:3600")))
	text := b.t("power.title")
	if p := b.host.Power().Pending(); p != nil {
		text += "\n\n" + b.t("st.pending", b.t("power."+p.Action), p.At.Format("15:04"))
		rows = append(rows, row(btn(b.t("btn.cancel_power"), "pwx")))
	}
	rows = append(rows, row(btn(b.t("btn.back"), "menu:main")))
	b.show(ctx, editID, text, kb(rows...))
}

func (b *Bot) show(ctx context.Context, editID int, text string, markup *tg.InlineKeyboard) {
	if editID != 0 {
		if err := b.c.EditMessageText(ctx, b.admin, editID, text, tg.SendOpts{Markup: markup, NoPreview: true}); err == nil {
			return
		}
	}
	b.reply(ctx, text, markup)
}

func (b *Bot) askPower(ctx context.Context, action string, editID int) {
	if action == power.Lock {
		b.doPower(ctx, action, editID)
		return
	}
	warn := ""
	if (action == power.Reboot || action == power.Shutdown) && power.DiskEncrypted() {
		warn = "\n\n" + b.t("power.luks_warning")
	}
	if action == power.Suspend || action == power.Hibernate || action == power.Shutdown {
		warn += "\n\n" + b.t("power.offline_warning")
	}
	yes := b.confirm(action, func(ctx context.Context) {
		b.guard(ctx, b.t("power."+action), func(ctx context.Context) { b.doPower(ctx, action, 0) })
	})
	text := b.t("power.confirm", b.t("power."+action)) + warn
	b.show(ctx, editID, text, kb(row(btn(b.t("btn.yes_do", b.t("power."+action)), yes), btn(b.t("btn.no"), "cf:no"))))
}

func (b *Bot) doPower(ctx context.Context, action string, editID int) {
	if editID != 0 {
		_ = b.c.EditReplyMarkup(ctx, b.admin, editID, nil)
	}
	if action != power.Lock {
		b.reply(ctx, b.t("power.doing", b.t("power."+action)))
	}
	err := b.host.Power().Run(ctx, action)
	b.audit("power."+action, "", err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	if action == power.Lock {
		b.reply(ctx, b.t("power.locked"))
	}
}

func (b *Bot) schedulePower(ctx context.Context, action string, d time.Duration, editID int) {
	p, err := b.host.Power().Schedule(action, d)
	b.audit("power.schedule", action+" in "+d.String(), err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	desktop.Notify("Omaremote", b.t("local.power_scheduled", b.t("power."+action), p.At.Format("15:04")), true)
	b.show(ctx, editID, b.t("power.scheduled", b.t("power."+action), p.At.Format("15:04")), kb(row(btn(b.t("btn.cancel_power"), "pwx"))))
}

func (b *Bot) cancelPower(ctx context.Context, editID int) {
	if b.host.Power().Cancel() {
		b.audit("power.cancel", "", nil)
		desktop.Notify("Omaremote", b.t("local.power_cancelled"), false)
		b.show(ctx, editID, b.t("power.cancelled"), nil)
		return
	}
	b.show(ctx, editID, b.t("power.nothing_pending"), nil)
}

// --- camera / recording ------------------------------------------------------------

func (b *Bot) camera(ctx context.Context) {
	_ = b.c.SendChatAction(ctx, b.admin, "upload_photo")
	data, err := screen.CameraPhoto(ctx, b.host.Config().Files.CameraDevice)
	b.audit("camera", "", err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	if b.host.Config().Privacy.NotifyLocalCapture {
		desktop.Notify("Omaremote", b.t("local.camera"), false)
	}
	_, err = b.c.SendFile(ctx, "sendPhoto", b.admin, tg.InputFile{Field: "photo", Name: "camera.jpg", Reader: strings.NewReader(string(data))},
		"📷 "+time.Now().Format("15:04:05"), tg.SendOpts{Markup: kb(row(btn(b.t("btn.again"), "cam")))})
	if err != nil {
		b.fail(ctx, err)
	}
}

func (b *Bot) recordMenu(ctx context.Context, editID int) {
	b.show(ctx, editID, b.t("rec.title"), kb(
		row(btn("10s", "rec:10"), btn("30s", "rec:30"), btn("60s", "rec:60"), btn("120s", "rec:120")),
		row(btn(b.t("btn.back"), "menu:main"))))
}

func (b *Bot) record(ctx context.Context, secs int) {
	if b.host.Recorder().Busy() {
		b.reply(ctx, b.t("rec.busy"))
		return
	}
	msg := b.reply(ctx, b.t("rec.started", secs))
	if b.host.Config().Privacy.NotifyLocalCapture {
		desktop.Notify("Omaremote", b.t("local.recording", secs), false)
	}
	path, err := b.host.Recorder().Record(ctx, "", secs, false)
	b.audit("record", fmt.Sprintf("%ds", secs), err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	defer os.Remove(path)
	_ = b.c.SendChatAction(ctx, b.admin, "upload_video")
	if err := b.SendVideo(path, fmt.Sprintf("🎥 %ds · %s", secs, time.Now().Format("15:04"))); err != nil {
		b.fail(ctx, err)
		return
	}
	if msg != nil {
		_ = b.c.DeleteMessage(ctx, b.admin, msg.MessageID)
	}
}

// --- clipboard / notify / open --------------------------------------------------------

func (b *Bot) clipboardGet(ctx context.Context) {
	c, err := clipboard.Get(ctx)
	b.audit("clipboard.get", "", err)
	switch {
	case err != nil:
		b.fail(ctx, err)
	case c.Empty:
		b.reply(ctx, b.t("clip.empty"))
	case c.Image != nil:
		if err := b.SendPhoto(c.Image, "clipboard.png", "📋"); err != nil {
			b.fail(ctx, err)
		}
	case len(c.Text) <= inlineOutput:
		b.reply(ctx, "📋 <pre>"+esc(c.Text)+"</pre>")
	default:
		_, err := b.c.SendFile(ctx, "sendDocument", b.admin, tg.InputFile{Field: "document", Name: "clipboard.txt", Reader: strings.NewReader(c.Text)}, "📋", tg.SendOpts{})
		if err != nil {
			b.fail(ctx, err)
		}
	}
}

func (b *Bot) openURL(ctx context.Context, raw string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if raw == "" || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		b.reply(ctx, b.t("open.usage"))
		return
	}
	err = desktop.Start("xdg-open", u.String())
	b.audit("open", u.String(), err)
	b.okOrFail(ctx, err, b.t("open.done", esc(u.String())))
}

// --- processes ----------------------------------------------------------------------

func (b *Bot) processes(ctx context.Context, sortBy string, editID int) {
	ps := b.host.Sys().Processes(ctx, sortBy, 12)
	var sb strings.Builder
	sb.WriteString(b.t("ps.title") + "\n<pre>")
	fmt.Fprintf(&sb, "%7s %5s %5s %s\n", "PID", "CPU%", "MEM%", "NAME")
	for _, p := range ps {
		fmt.Fprintf(&sb, "%7d %5.1f %5.1f %s\n", p.PID, p.CPU, p.Mem, esc(trimTo(p.Name, 20)))
	}
	sb.WriteString("</pre>" + b.t("ps.hint"))
	var rows [][]tg.InlineButton
	var cur []tg.InlineButton
	for i, p := range ps {
		if i >= 6 || !p.Own {
			continue
		}
		cur = append(cur, btn("✖ "+trimTo(p.Name, 10), fmt.Sprintf("ps:k:%d", p.PID)))
		if len(cur) == 3 {
			rows = append(rows, cur)
			cur = nil
		}
	}
	if len(cur) > 0 {
		rows = append(rows, cur)
	}
	rows = append(rows, row(btn("CPU", "ps:cpu"), btn("RAM", "ps:mem"), btn(b.t("btn.refresh"), "ps:"+sortBy)))
	rows = append(rows, row(btn(b.t("btn.back"), "menu:main")))
	b.show(ctx, editID, sb.String(), kb(rows...))
}

func (b *Bot) askKill(ctx context.Context, pid int, force bool) {
	name := strconv.Itoa(pid)
	if c, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
		name = strings.TrimSpace(string(c)) + " (" + name + ")"
	}
	do := func(force bool) func(ctx context.Context) {
		return func(ctx context.Context) {
			b.guard(ctx, b.t("label.kill"), func(ctx context.Context) {
				err := sysinfo.Kill(pid, force)
				b.audit("kill", fmt.Sprintf("%s force=%v", name, force), err)
				b.okOrFail(ctx, err, b.t("ps.killed", esc(name)))
			})
		}
	}
	b.reply(ctx, b.t("ps.kill_confirm", esc(name)), kb(row(
		btn(b.t("btn.terminate"), b.confirm("kill", do(false))),
		btn(b.t("btn.force_kill"), b.confirm("kill9", do(true))),
		btn(b.t("btn.no"), "cf:no"))))
}

// --- files ----------------------------------------------------------------------------

func (b *Bot) listDir(ctx context.Context, p string) {
	l, err := files.List(p, b.host.Config().Files.ShowHidden)
	b.audit("files.list", l.Path, err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "📁 <code>%s</code>\n", esc(trimTo(l.Path, 300)))
	shown := 0
	for _, e := range l.Entries {
		var line string
		if e.IsDir {
			line = fmt.Sprintf("📂 %s/\n", esc(trimTo(e.Name, 80)))
		} else {
			line = fmt.Sprintf("📄 %s <i>%s</i>\n", esc(trimTo(e.Name, 80)), humanSize(e.Size))
		}
		// Telegram refuses a message over 4096 characters: long names could
		// push 60 lines past it, and then nothing at all would arrive.
		if shown >= 60 || sb.Len()+len(line) > 3500 {
			fmt.Fprintf(&sb, b.t("files.more")+"\n", len(l.Entries)-shown)
			break
		}
		sb.WriteString(line)
		shown++
	}
	if len(l.Entries) == 0 {
		sb.WriteString(b.t("files.empty") + "\n")
	}
	sb.WriteString(b.t("files.hint"))
	b.reply(ctx, sb.String())
}

func (b *Bot) getFile(ctx context.Context, p string) {
	path, err := files.Clean(p)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		b.audit("files.get", path, err)
		b.fail(ctx, err)
		return
	}
	_ = b.c.SendChatAction(ctx, b.admin, "upload_document")
	if st.IsDir() {
		// A folder of its own: the archive's name may already exist in /tmp.
		dir, err := os.MkdirTemp("", "omaremote-")
		if err != nil {
			b.fail(ctx, err)
			return
		}
		defer os.RemoveAll(dir)
		zipPath := filepath.Join(dir, files.SafeName(filepath.Base(path))+".zip")
		tmp, err := os.OpenFile(zipPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			b.fail(ctx, err)
			return
		}
		err = files.WriteZip(tmp, path, maxBotUpload)
		tmp.Close()
		if err != nil {
			b.audit("files.get", path, err)
			b.fail(ctx, err)
			return
		}
		err = b.SendFile(zipPath, "📦 <code>"+esc(trimTo(path, 600))+"</code>")
		b.audit("files.get", path+" (zip)", err)
		if err != nil {
			b.fail(ctx, err)
		}
		return
	}
	err = b.SendFile(path, "📄 <code>"+esc(trimTo(path, 600))+"</code>")
	b.audit("files.get", path, err)
	if err != nil {
		b.fail(ctx, err)
	}
}

// Telegram lets bots download files up to 20 MB.
const maxBotDownload = 20 << 20

func (b *Bot) saveUpload(ctx context.Context, fileID, name string, size int64) {
	if size > maxBotDownload {
		b.reply(ctx, b.t("upload.too_big", humanSize(size)))
		return
	}
	cfg := b.host.Config()
	f, err := b.c.GetFile(ctx, fileID)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	rc, err := b.c.Download(ctx, f)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	defer rc.Close()
	path, err := files.SaveUpload(cfg.Files.UploadDir, name, rc, int64(cfg.Files.MaxUploadMB)<<20)
	b.audit("upload", path, err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	b.reply(ctx, b.t("upload.saved", esc(path)), kb(row(btn(b.t("btn.open_file"), b.confirm("open", func(ctx context.Context) {
		err := desktop.Start("xdg-open", path)
		b.okOrFail(ctx, err, b.t("done"))
	})))))
}

// --- windows --------------------------------------------------------------------------

func (b *Bot) windows(ctx context.Context, editID int) {
	cs, err := hypr.Clients(ctx)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	var sb strings.Builder
	sb.WriteString(b.t("win.title") + "\n")
	var rows [][]tg.InlineButton
	for i, c := range cs {
		if i >= 12 {
			break
		}
		fmt.Fprintf(&sb, "%d. <b>%s</b> — %s <i>[ws %d]</i>\n", i+1, esc(trimTo(c.Class, 24)), esc(trimTo(c.Title, 48)), c.Workspace.ID)
		rows = append(rows, row(btn(fmt.Sprintf("🎯 %d %s", i+1, trimTo(c.Class, 16)), "win:f:"+c.Address), btn("✖", "win:c:"+c.Address)))
	}
	if len(cs) == 0 {
		sb.WriteString(b.t("win.none"))
	}
	if ws, err := hypr.Workspaces(ctx); err == nil && len(ws) > 0 {
		var r []tg.InlineButton
		for _, w := range ws {
			if len(r) == 8 {
				break
			}
			r = append(r, btn(strconv.Itoa(w.ID), fmt.Sprintf("ws:%d", w.ID)))
		}
		rows = append(rows, r)
	}
	rows = append(rows, row(btn(b.t("btn.refresh"), "win"), btn(b.t("btn.back"), "menu:main")))
	b.show(ctx, editID, sb.String(), kb(rows...))
}

// --- media ------------------------------------------------------------------------------

func (b *Bot) mediaText(ctx context.Context) string {
	var sb strings.Builder
	sb.WriteString(b.t("media.title") + "\n")
	if v := media.GetVolume(ctx); v.Available {
		mute := ""
		if v.Muted {
			mute = " 🔇"
		}
		fmt.Fprintf(&sb, "🔊 %d%% <code>%s</code>%s\n", v.Percent, bar(float64(v.Percent), 10), mute)
	}
	if br := media.GetBrightness(ctx); br.Available {
		fmt.Fprintf(&sb, "☀️ %d%% <code>%s</code>\n", br.Percent, bar(float64(br.Percent), 10))
	}
	if ps, err := media.Players(ctx); err == nil && len(ps) > 0 {
		p := ps[0]
		icon := "⏸"
		if p.Status == "Playing" {
			icon = "▶️"
		}
		line := fmt.Sprintf("%s <b>%s</b>", icon, esc(p.Name))
		if p.Title != "" {
			line += ": " + esc(trimTo(p.Title, 60))
		}
		if p.Artist != "" {
			line += " — " + esc(trimTo(p.Artist, 40))
		}
		sb.WriteString(line + "\n")
	} else {
		sb.WriteString(b.t("media.no_player") + "\n")
	}
	return sb.String()
}

func (b *Bot) mediaMenu(ctx context.Context, editID int) {
	rows := [][]tg.InlineButton{
		row(btn("🔉 −10", "md:v-"), btn("🔇", "md:mute"), btn("🔊 +10", "md:v+")),
		row(btn("⏮", "md:prev"), btn("⏯", "md:pp"), btn("⏭", "md:next")),
	}
	if media.GetBrightness(ctx).Available {
		rows = append(rows, row(btn("🔅 −10", "md:b-"), btn("🔆 +10", "md:b+")))
	}
	rows = append(rows, row(btn(b.t("btn.refresh"), "menu:media"), btn(b.t("btn.back"), "menu:main")))
	b.show(ctx, editID, b.mediaText(ctx), kb(rows...))
}

func (b *Bot) volume(ctx context.Context, arg string) {
	var err error
	switch arg = strings.TrimSpace(strings.ToLower(arg)); arg {
	case "":
		b.mediaMenu(ctx, 0)
		return
	case "up", "+":
		err = media.StepVolume(ctx, 10)
	case "down", "-":
		err = media.StepVolume(ctx, -10)
	case "mute", "unmute", "toggle":
		err = media.SetMute(ctx, false, true)
	default:
		n, perr := strconv.Atoi(strings.TrimSuffix(arg, "%"))
		if perr != nil {
			b.reply(ctx, b.t("vol.usage"))
			return
		}
		err = media.SetVolume(ctx, n)
	}
	b.audit("volume", arg, err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	v := media.GetVolume(ctx)
	b.reply(ctx, fmt.Sprintf("🔊 %d%%", v.Percent))
}

func (b *Bot) brightness(ctx context.Context, arg string) {
	cur := media.GetBrightness(ctx)
	if !cur.Available {
		b.reply(ctx, b.t("bright.none"))
		return
	}
	var err error
	switch arg = strings.TrimSpace(arg); arg {
	case "":
		b.mediaMenu(ctx, 0)
		return
	case "+", "up":
		err = media.SetBrightness(ctx, cur.Percent+10)
	case "-", "down":
		err = media.SetBrightness(ctx, cur.Percent-10)
	default:
		n, perr := strconv.Atoi(strings.TrimSuffix(arg, "%"))
		if perr != nil {
			b.reply(ctx, b.t("bright.usage"))
			return
		}
		err = media.SetBrightness(ctx, n)
	}
	b.audit("brightness", arg, err)
	if err != nil {
		b.fail(ctx, err)
		return
	}
	b.reply(ctx, fmt.Sprintf("☀️ %d%%", media.GetBrightness(ctx).Percent))
}

// --- omarchy ----------------------------------------------------------------------------

func onOff(on bool) string {
	if on {
		return "✅"
	}
	return "▫️"
}

func (b *Bot) omarchyMenu(ctx context.Context, editID int) {
	st := omarchy.Get(ctx)
	if !st.Available {
		b.show(ctx, editID, b.t("omarchy.none"), nil)
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s\n🎨 %s: <b>%s</b>\n", b.t("omarchy.title"), b.t("omarchy.theme"), esc(st.Theme))
	if st.PowerProfile != "" {
		fmt.Fprintf(&sb, "⚡ %s: <b>%s</b>\n", b.t("omarchy.profile"), esc(st.PowerProfile))
	}
	rows := [][]tg.InlineButton{
		row(btn(onOff(st.Nightlight)+" "+b.t("omarchy.nightlight"), "om:night"), btn(onOff(st.StayAwake)+" "+b.t("omarchy.awake"), "om:awake")),
		row(btn(onOff(st.Silenced)+" "+b.t("omarchy.dnd"), "om:dnd"), btn(b.t("omarchy.next_bg"), "om:bg")),
	}
	if len(st.PowerProfiles) > 0 {
		var r []tg.InlineButton
		for _, p := range st.PowerProfiles {
			mark := ""
			if p == st.PowerProfile {
				mark = "• "
			}
			r = append(r, btn(mark+p, "om:pp:"+p))
		}
		rows = append(rows, r)
	}
	var r []tg.InlineButton
	for i, th := range st.Themes {
		if i >= 24 {
			break
		}
		label := th
		if th == st.Theme {
			label = "• " + th
		}
		// By name when it fits Telegram's 64-byte button data, so a theme
		// added or removed since the menu was shown cannot shift the choice.
		data := "om:tn:" + th
		if len(data) > 64 {
			data = fmt.Sprintf("om:th:%d", i)
		}
		r = append(r, btn(trimTo(label, 18), data))
		if len(r) == 3 {
			rows = append(rows, r)
			r = nil
		}
	}
	if len(r) > 0 {
		rows = append(rows, r)
	}
	rows = append(rows, row(btn(b.t("btn.back"), "menu:main")))
	b.show(ctx, editID, sb.String(), kb(rows...))
}

func (b *Bot) omarchyAction(ctx context.Context, arg string, msgID int) {
	st := omarchy.Get(ctx)
	var err error
	switch {
	case arg == "night":
		err = omarchy.Toggle(ctx, "nightlight", !st.Nightlight)
	case arg == "awake":
		err = omarchy.Toggle(ctx, "stay_awake", !st.StayAwake)
	case arg == "dnd":
		err = omarchy.Toggle(ctx, "silence", !st.Silenced)
	case arg == "bg":
		err = omarchy.NextBackground(ctx)
	case strings.HasPrefix(arg, "pp:"):
		err = omarchy.SetPowerProfile(ctx, strings.TrimPrefix(arg, "pp:"))
	case strings.HasPrefix(arg, "tn:"):
		_ = b.c.SendChatAction(ctx, b.admin, "typing")
		err = omarchy.SetTheme(ctx, strings.TrimPrefix(arg, "tn:"))
	case strings.HasPrefix(arg, "th:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(arg, "th:"))
		if i < 0 || i >= len(st.Themes) {
			err = fmt.Errorf("unknown theme")
		} else {
			_ = b.c.SendChatAction(ctx, b.admin, "typing")
			err = omarchy.SetTheme(ctx, st.Themes[i])
		}
	}
	b.audit("omarchy."+arg, "", err)
	if err != nil {
		b.fail(ctx, err)
	}
	b.omarchyMenu(ctx, msgID)
}

// --- macros -----------------------------------------------------------------------------

func (b *Bot) macros(ctx context.Context, editID int) {
	ms := b.host.Config().Macros
	if len(ms) == 0 {
		b.show(ctx, editID, b.t("macros.none"), nil)
		return
	}
	var rows [][]tg.InlineButton
	var r []tg.InlineButton
	for _, m := range ms {
		r = append(r, btn(strings.TrimSpace(m.Icon+" "+m.Name), "mac:"+m.ID))
		if len(r) == 2 {
			rows = append(rows, r)
			r = nil
		}
	}
	if len(r) > 0 {
		rows = append(rows, r)
	}
	rows = append(rows, row(btn(b.t("btn.back"), "menu:main")))
	b.show(ctx, editID, b.t("macros.title"), kb(rows...))
}

func (b *Bot) runMacro(ctx context.Context, id string) {
	var macro *config.Macro
	for _, m := range b.host.Config().Macros {
		if m.ID == id {
			m := m
			macro = &m
		}
	}
	if macro == nil {
		b.reply(ctx, b.t("macros.unknown"))
		return
	}
	run := func(ctx context.Context) {
		b.guard(ctx, macro.Name, func(ctx context.Context) {
			b.audit("macro", macro.ID, nil)
			b.runCommand(ctx, macro.Command)
		})
	}
	if macro.Confirm {
		b.reply(ctx, b.t("macros.confirm", esc(macro.Name)), kb(row(btn(b.t("btn.yes"), b.confirm(macro.ID, run)), btn(b.t("btn.no"), "cf:no"))))
		return
	}
	run(ctx)
}

// --- webapp / log / settings / panic -----------------------------------------------------

func (b *Bot) webapp(ctx context.Context) {
	u := b.host.WebAppURL()
	if u == "" {
		st := b.host.Status()
		reason := st.TunnelError
		if reason == "" {
			reason = st.TunnelState
		}
		b.reply(ctx, b.t("webapp.unavailable", esc(reason)))
		return
	}
	b.sendPanelButton(ctx, b.t("webapp.open"), u)
}

func (b *Bot) showLog(ctx context.Context, editID int) {
	entries := b.host.Audit().Recent(15)
	var sb strings.Builder
	sb.WriteString(b.t("log.title") + "\n")
	for _, e := range entries {
		mark := "✅"
		if !e.OK {
			mark = "❌"
		}
		line := fmt.Sprintf("%s <code>%s</code> %s · <b>%s</b>", mark, e.Time.Format("01-02 15:04"), esc(e.Source), esc(e.Action))
		if e.Detail != "" {
			line += " — " + esc(trimTo(e.Detail, 60))
		}
		sb.WriteString(line + "\n")
	}
	if len(entries) == 0 {
		sb.WriteString(b.t("log.empty"))
	}
	b.show(ctx, editID, sb.String(), kb(row(btn(b.t("btn.refresh"), "log"), btn(b.t("btn.back"), "menu:main"))))
}

func (b *Bot) settings(ctx context.Context, editID int) {
	cfg := b.host.Config()
	sec := b.host.Store().Secrets()
	a := cfg.Alerts
	text := b.t("settings.title", strings.ToUpper(cfg.Language), onOff(sec.PinHash != ""), onOff(sec.BiometricHash != ""))
	rows := [][]tg.InlineButton{
		row(btn("🇷🇺 Русский", "lang:ru"), btn("🇬🇧 English", "lang:en")),
		row(btn(onOff(a.Online)+" "+b.t("set.online"), "al:online"), btn(onOff(a.Power)+" "+b.t("set.power"), "al:power")),
		row(btn(onOff(a.Battery)+" "+b.t("set.battery"), "al:battery"), btn(onOff(a.Temperature)+" "+b.t("set.temp"), "al:temp")),
		row(btn(onOff(a.Disk)+" "+b.t("set.disk"), "al:disk"), btn(onOff(a.Unauthorized)+" "+b.t("set.stranger"), "al:stranger")),
		row(btn(onOff(a.ForwardNotifications)+" "+b.t("set.forward"), "al:forward")),
		row(btn(onOff(cfg.Privacy.NotifyLocalSessions)+" "+b.t("set.local_sessions"), "al:localsess"), btn(onOff(cfg.Privacy.NotifyLocalCapture)+" "+b.t("set.local_capture"), "al:localcap")),
		row(btn(b.t("btn.back"), "menu:main")),
	}
	b.show(ctx, editID, text, kb(rows...))
}

func (b *Bot) toggleSetting(ctx context.Context, key string, msgID int) {
	_, err := b.host.Store().Update(func(c *config.Config) error {
		switch key {
		case "online":
			c.Alerts.Online = !c.Alerts.Online
		case "power":
			c.Alerts.Power = !c.Alerts.Power
		case "battery":
			c.Alerts.Battery = !c.Alerts.Battery
		case "temp":
			c.Alerts.Temperature = !c.Alerts.Temperature
		case "disk":
			c.Alerts.Disk = !c.Alerts.Disk
		case "stranger":
			c.Alerts.Unauthorized = !c.Alerts.Unauthorized
		case "forward":
			c.Alerts.ForwardNotifications = !c.Alerts.ForwardNotifications
		case "localsess":
			c.Privacy.NotifyLocalSessions = !c.Privacy.NotifyLocalSessions
		case "localcap":
			c.Privacy.NotifyLocalCapture = !c.Privacy.NotifyLocalCapture
		}
		return nil
	})
	b.audit("settings."+key, "", err)
	if err != nil {
		b.fail(ctx, err)
	}
	b.host.Changed()
	b.settings(ctx, msgID)
}

func (b *Bot) setLanguage(ctx context.Context, lang string, msgID int) {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if !i18n.Supported(lang) {
		b.reply(ctx, "ru | en")
		return
	}
	_, err := b.host.Store().Update(func(c *config.Config) error { c.Language = lang; return nil })
	if err != nil {
		b.fail(ctx, err)
		return
	}
	b.audit("settings.language", lang, nil)
	ctx2, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = b.c.SetMyCommands(ctx2, b.admin, b.commands(), "")
	b.resendMenu()
	b.host.Changed()
	if msgID != 0 {
		b.settings(ctx, msgID)
	}
	b.reply(ctx, b.t("lang.set"), b.replyKeyboard())
}

func (b *Bot) askPanic(ctx context.Context) {
	yes := b.confirm("panic", func(ctx context.Context) {
		b.reply(ctx, b.t("panic.done"))
		b.host.Panic("bot")
	})
	b.reply(ctx, b.t("panic.confirm"), kb(row(btn(b.t("btn.panic_yes"), yes), btn(b.t("btn.no"), "cf:no"))))
}

// --- callbacks ---------------------------------------------------------------------------

func (b *Bot) onCallback(ctx context.Context, q *tg.CallbackQuery) {
	msgID := 0
	if q.Message != nil {
		msgID = q.Message.MessageID
	}
	ack := func(text string) { _ = b.c.AnswerCallback(ctx, q.ID, text, false) }
	if !b.chatControls() {
		// Buttons left over in old messages: everything is in the panel now.
		_ = b.c.AnswerCallback(ctx, q.ID, b.t("panel.moved"), true)
		return
	}
	if !b.hasPIN() {
		_ = b.c.AnswerCallback(ctx, q.ID, b.t("chat.need_pin_alert"), true)
		return
	}
	if b.needsPIN() {
		// Run the button once the PIN is given; its own answer to Telegram
		// may come too late by then, which is harmless.
		_ = b.c.AnswerCallback(ctx, q.ID, b.t("chat.locked_alert"), false)
		b.guard(ctx, "", func(ctx context.Context) { b.callback(ctx, q, msgID, ack) })
		return
	}
	b.callback(ctx, q, msgID, ack)
}

// callback runs a button press in the unlocked chat.
func (b *Bot) callback(ctx context.Context, q *tg.CallbackQuery, msgID int, ack func(string)) {
	data := q.Data
	prefix, arg, _ := strings.Cut(data, ":")
	switch prefix {
	case "menu":
		ack("")
		switch arg {
		case "main":
			b.show(ctx, msgID, b.t("menu.title"), b.mainMenu())
		case "power":
			b.powerMenu(ctx, msgID)
		case "media":
			b.mediaMenu(ctx, msgID)
		case "omarchy":
			b.omarchyMenu(ctx, msgID)
		case "rec":
			b.recordMenu(ctx, msgID)
		case "settings":
			b.settings(ctx, msgID)
		}
	case "st":
		ack("")
		if arg == "r" {
			b.status(ctx, msgID)
		} else {
			b.status(ctx, 0)
		}
	case "ss":
		ack(b.t("toast.capturing"))
		switch {
		case arg == "all":
			b.screenshot(ctx, screen.Target{})
		case arg == "w":
			b.screenshot(ctx, screen.Target{Window: true})
		case strings.HasPrefix(arg, "m:"):
			b.screenshot(ctx, screen.Target{Output: strings.TrimPrefix(arg, "m:")})
		case strings.HasPrefix(arg, "o:"):
			b.sendOriginal(ctx, strings.TrimPrefix(arg, "o:"))
		}
	case "cf":
		if arg == "no" {
			ack(b.t("toast.cancelled"))
			_ = b.c.EditReplyMarkup(ctx, b.admin, msgID, nil)
			return
		}
		p, ok := b.takeConfirm(arg)
		if !ok {
			ack(b.t("toast.expired"))
			_ = b.c.EditReplyMarkup(ctx, b.admin, msgID, nil)
			return
		}
		ack("")
		_ = b.c.EditReplyMarkup(ctx, b.admin, msgID, nil)
		p.run(ctx)
	case "pw":
		ack("")
		b.askPower(ctx, arg, msgID)
	case "pwd":
		ack("")
		action, secs, _ := strings.Cut(arg, ":")
		n, _ := strconv.Atoi(secs)
		b.guard(ctx, b.t("power."+action), func(ctx context.Context) {
			b.schedulePower(ctx, action, time.Duration(n)*time.Second, msgID)
		})
	case "pwx":
		ack("")
		b.cancelPower(ctx, msgID)
	case "sh":
		ack("")
		if arg == "off" {
			_ = b.c.EditReplyMarkup(ctx, b.admin, msgID, nil)
			b.setShellMode(ctx, false)
		} else {
			b.command(ctx, "sh", "")
		}
	case "job":
		id, _ := strconv.ParseInt(arg, 10, 64)
		if b.host.Jobs().Stop(id) {
			ack(b.t("toast.stopping"))
		} else {
			ack(b.t("toast.finished"))
		}
	case "cam":
		ack(b.t("toast.capturing"))
		b.guard(ctx, b.t("label.camera"), b.camera)
	case "rec":
		n, _ := strconv.Atoi(arg)
		if n <= 0 {
			n = b.host.Config().Files.RecordSeconds
		}
		ack("")
		go b.record(context.WithoutCancel(ctx), n)
	case "clip":
		ack("")
		b.guard(ctx, b.t("label.clipboard"), b.clipboardGet)
	case "ps":
		switch {
		case arg == "cpu" || arg == "mem":
			ack("")
			b.processes(ctx, arg, msgID)
		case strings.HasPrefix(arg, "k:"):
			ack("")
			pid, _ := strconv.Atoi(strings.TrimPrefix(arg, "k:"))
			b.askKill(ctx, pid, false)
		}
	case "win":
		switch {
		case arg == "":
			ack("")
			b.windows(ctx, msgID)
		case strings.HasPrefix(arg, "f:"):
			err := hypr.FocusWindow(ctx, strings.TrimPrefix(arg, "f:"))
			b.audit("window.focus", "", err)
			ack(b.errText(err, b.t("toast.done")))
		case strings.HasPrefix(arg, "c:"):
			err := hypr.CloseWindow(ctx, strings.TrimPrefix(arg, "c:"))
			b.audit("window.close", "", err)
			ack(b.errText(err, b.t("toast.done")))
			time.Sleep(400 * time.Millisecond)
			b.windows(ctx, msgID)
		}
	case "ws":
		n, _ := strconv.Atoi(arg)
		err := hypr.SwitchWorkspace(ctx, n)
		b.audit("workspace", arg, err)
		ack(b.errText(err, b.t("toast.done")))
	case "md":
		var err error
		switch arg {
		case "v+":
			err = media.StepVolume(ctx, 10)
		case "v-":
			err = media.StepVolume(ctx, -10)
		case "mute":
			err = media.SetMute(ctx, false, true)
		case "pp":
			err = media.PlayerAction(ctx, "", "play-pause")
		case "next":
			err = media.PlayerAction(ctx, "", "next")
		case "prev":
			err = media.PlayerAction(ctx, "", "previous")
		case "b+":
			err = media.SetBrightness(ctx, media.GetBrightness(ctx).Percent+10)
		case "b-":
			err = media.SetBrightness(ctx, media.GetBrightness(ctx).Percent-10)
		}
		ack(b.errText(err, ""))
		time.Sleep(250 * time.Millisecond)
		b.mediaMenu(ctx, msgID)
	case "om":
		ack("")
		b.omarchyAction(ctx, arg, msgID)
	case "mac":
		ack("")
		if arg == "" {
			b.macros(ctx, msgID)
		} else {
			b.runMacro(ctx, arg)
		}
	case "log":
		ack("")
		b.showLog(ctx, msgID)
	case "al":
		ack("")
		b.toggleSetting(ctx, arg, msgID)
	case "lang":
		ack("")
		b.setLanguage(ctx, arg, msgID)
	case "panic":
		ack("")
		b.askPanic(ctx)
	default:
		ack("")
	}
}

func (b *Bot) errText(err error, ok string) string {
	if err != nil {
		return "⚠️ " + trimTo(i18n.Message(b.lang(), err), 180)
	}
	return ok
}
