// Package bot is the Telegram side of Omaremote: it long-polls for updates,
// answers only the configured admin in a private chat, and turns commands
// and button presses into actions on the computer.
package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/config"
	"omaremote/internal/core"
	"omaremote/internal/i18n"
	"omaremote/internal/tg"
)

// Bot is one running Telegram bot.
type Bot struct {
	host  core.Host
	c     *tg.Client
	admin int64
	log   *slog.Logger

	me *tg.User

	mu        sync.Mutex
	shellMode bool
	cwd       string
	elevated  time.Time
	pending   map[string]pendingAction
	awaitPIN  *pendingAction
	strangers map[int64]time.Time
	shots     map[string]shot
	// The chat menu button: menuWant is the link it should open, menuSent
	// the one Telegram last accepted (menuOK). menuLoop applies menuWant in
	// order and retries until Telegram takes it.
	menuWant string
	menuSent string
	menuOK   bool
	menuKick chan struct{}
	// panelWaiting: the admin asked for the panel before the link was ready.
	panelWaiting bool
	// panelMu serialises the file of panel messages (panel.go).
	panelMu sync.Mutex
	sem     chan struct{}
	ctx     context.Context
}

type pendingAction struct {
	label   string
	run     func(ctx context.Context)
	expires time.Time
}

type shot struct {
	data    []byte
	name    string
	expires time.Time
}

// StateFunc receives bot state changes.
type StateFunc func(state, username, errText string)

// New creates a bot for token answering adminID.
func New(host core.Host, token, apiBase string, adminID int64, log *slog.Logger) *Bot {
	home, _ := os.UserHomeDir()
	return &Bot{
		host: host, c: tg.New(token, apiBase), admin: adminID, log: log,
		cwd: home, pending: map[string]pendingAction{}, strangers: map[int64]time.Time{},
		shots: map[string]shot{}, sem: make(chan struct{}, 6), menuKick: make(chan struct{}, 1),
	}
}

// Client exposes the API client (for the self-test).
func (b *Bot) Client() *tg.Client { return b.c }

func (b *Bot) lang() string { return b.host.Lang() }

func (b *Bot) t(key string, args ...any) string { return i18n.T(b.lang(), key, args...) }

// Run polls until ctx ends or the token is rejected.
func (b *Bot) Run(ctx context.Context, onState StateFunc) error {
	b.mu.Lock()
	b.ctx = ctx
	b.mu.Unlock()
	go b.menuLoop(ctx)
	onState(core.BotStarting, "", "")
	backoff := time.Second
	for {
		me, err := b.c.GetMe(ctx)
		if err == nil {
			b.me = me
			break
		}
		if ctx.Err() != nil {
			return nil
		}
		if tg.IsUnauthorized(err) {
			onState(core.BotError, "", i18n.T(b.lang(), "err.token_rejected"))
			return err
		}
		onState(core.BotStarting, "", err.Error())
		if !sleep(ctx, backoff) {
			return nil
		}
		backoff = min(backoff*2, 60*time.Second)
	}
	_ = b.c.DeleteWebhook(ctx)
	b.setupMenu(ctx)
	onState(core.BotOnline, b.me.Username, "")
	b.log.Info("bot online", "username", b.me.Username)

	// Messages are handled one at a time, in the order they were sent: a
	// shell "cd" must land before the command typed after it, and a PIN
	// before what it unlocks. Button presses run alongside, so "Stop" works
	// while a long command holds the message queue.
	msgs := make(chan tg.Update, 64)
	go b.messageWorker(ctx, msgs)

	var offset int64
	backoff = time.Second
	conflictSince := time.Time{}
	for ctx.Err() == nil {
		ups, err := b.c.GetUpdates(ctx, offset, 50)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			switch {
			case tg.IsUnauthorized(err):
				onState(core.BotError, b.me.Username, i18n.T(b.lang(), "err.token_rejected"))
				return err
			case tg.IsConflict(err):
				if conflictSince.IsZero() {
					conflictSince = time.Now()
				}
				if time.Since(conflictSince) > 20*time.Second {
					onState(core.BotError, b.me.Username, i18n.T(b.lang(), "err.conflict"))
				}
			default:
				onState(core.BotStarting, b.me.Username, err.Error())
			}
			if !sleep(ctx, backoff) {
				return nil
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		if backoff != time.Second || !conflictSince.IsZero() {
			onState(core.BotOnline, b.me.Username, "")
		}
		backoff, conflictSince = time.Second, time.Time{}
		for _, u := range ups {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			u := u
			if u.Message != nil {
				select {
				case msgs <- u:
				case <-ctx.Done():
					return nil
				}
				continue
			}
			select {
			case b.sem <- struct{}{}:
			case <-ctx.Done():
				return nil
			}
			go func() {
				defer func() { <-b.sem }()
				b.safeHandle(ctx, u)
			}()
		}
		b.gc()
	}
	return nil
}

// messageWorker handles the admin's messages in order.
func (b *Bot) messageWorker(ctx context.Context, msgs <-chan tg.Update) {
	for {
		select {
		case <-ctx.Done():
			return
		case u := <-msgs:
			b.safeHandle(ctx, u)
		}
	}
}

// safeHandle handles one update; a panic is logged, not fatal.
func (b *Bot) safeHandle(ctx context.Context, u tg.Update) {
	defer func() {
		if r := recover(); r != nil {
			b.log.Error("handler panic", "panic", r)
		}
	}()
	b.handle(ctx, u)
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (b *Bot) gc() {
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, p := range b.pending {
		if now.After(p.expires) {
			delete(b.pending, k)
		}
	}
	for k, s := range b.shots {
		if now.After(s.expires) {
			delete(b.shots, k)
		}
	}
	for k, t := range b.strangers {
		if now.Sub(t) > time.Hour {
			delete(b.strangers, k)
		}
	}
	if b.awaitPIN != nil && now.After(b.awaitPIN.expires) {
		b.awaitPIN = nil
	}
}

// setupMenu scopes the command list to the admin's chat only (strangers see
// nothing) and points the menu button at the WebApp when it is reachable.
func (b *Bot) setupMenu(ctx context.Context) {
	_ = b.c.DeleteDefaultCommands(ctx)
	if err := b.c.SetMyCommands(ctx, b.admin, b.commands(), ""); err != nil {
		b.log.Warn("setMyCommands failed", "err", err)
	}
	b.UpdateMenuButton(b.host.WebAppURL())
}

// UpdateMenuButton asks for the chat menu button to open url ("" resets
// it). It returns at once; menuLoop sends the latest wish.
func (b *Bot) UpdateMenuButton(url string) {
	b.mu.Lock()
	b.menuWant = url
	b.mu.Unlock()
	select {
	case b.menuKick <- struct{}{}:
	default:
	}
}

// menuLoop keeps the menu button on the current link. Updates come from
// several goroutines (tunnel up, tunnel down, settings): one loop applies
// only the newest, so an old link can never land after a new one, and a
// failed request (no network yet at boot, a DNS hiccup when the tunnel
// restarts) is retried instead of leaving the button on a dead link.
func (b *Bot) menuLoop(ctx context.Context) {
	const maxBackoff = 2 * time.Minute
	backoff := 5 * time.Second
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.menuKick:
		case <-retry:
		}
		retry = nil
		b.mu.Lock()
		url := b.menuWant
		done := b.menuOK && b.menuSent == url
		b.mu.Unlock()
		if done {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := b.c.SetMenuButton(rctx, b.admin, b.t("menu.button"), url)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			b.log.Warn("setChatMenuButton failed; retrying", "err", err, "in", backoff)
			b.mu.Lock()
			b.menuOK = false
			b.mu.Unlock()
			retry = time.After(backoff)
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = 5 * time.Second
		b.mu.Lock()
		b.menuSent, b.menuOK = url, true
		waiting := b.panelWaiting && url != ""
		if waiting {
			b.panelWaiting = false
		}
		stale := b.menuWant != url
		b.mu.Unlock()
		if url != "" {
			pctx, cancel := context.WithTimeout(ctx, time.Minute)
			b.movePanelButtons(pctx, url)
			if waiting {
				b.panelMessage(pctx, url)
			}
			cancel()
		}
		if stale {
			// A newer link arrived while this one was being sent.
			select {
			case b.menuKick <- struct{}{}:
			default:
			}
		}
	}
}

// resendMenu makes the next update send the button even if it looks
// unchanged (its label follows the language).
func (b *Bot) resendMenu() {
	b.mu.Lock()
	b.menuOK = false
	b.mu.Unlock()
	b.UpdateMenuButton(b.host.WebAppURL())
}

// RefreshMenu re-applies the command list and menu button after a settings
// change (chat controls, language).
func (b *Bot) RefreshMenu() {
	b.mu.Lock()
	b.menuOK = false
	b.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(b.bg(), 30*time.Second)
		defer cancel()
		b.setupMenu(ctx)
	}()
}

func (b *Bot) authorized(from *tg.User, chat tg.Chat) bool {
	return from != nil && b.admin != 0 && from.ID == b.admin && chat.Type == "private" && chat.ID == b.admin
}

func (b *Bot) handle(ctx context.Context, u tg.Update) {
	switch {
	case u.Message != nil:
		m := u.Message
		if !b.authorized(m.From, m.Chat) {
			b.stranger(m.From, m.Chat, m.Text)
			return
		}
		b.onMessage(ctx, m)
	case u.CallbackQuery != nil:
		q := u.CallbackQuery
		chat := tg.Chat{}
		if q.Message != nil {
			chat = q.Message.Chat
		}
		if !b.authorized(&q.From, chat) {
			_ = b.c.AnswerCallback(ctx, q.ID, "", false)
			b.stranger(&q.From, chat, "callback:"+q.Data)
			return
		}
		b.onCallback(ctx, q)
	}
}

// stranger records an unauthorised attempt and alerts the admin (at most once
// per person per ten minutes). The stranger gets no reply at all.
func (b *Bot) stranger(from *tg.User, chat tg.Chat, text string) {
	id := int64(0)
	if from != nil {
		id = from.ID
	}
	who := from.DisplayName()
	if who == "" {
		who = "?"
	}
	// The bot only ever works in the admin's private chat: leave any group
	// or channel someone added it to.
	if chat.ID != 0 && chat.Type != "" && chat.Type != "private" {
		go func() {
			ctx, cancel := context.WithTimeout(b.bg(), 15*time.Second)
			defer cancel()
			_ = b.c.LeaveChat(ctx, chat.ID)
		}()
	}
	detail := fmt.Sprintf("%s id=%d chat=%s:%d", who, id, chat.Type, chat.ID)
	b.mu.Lock()
	last, seen := b.strangers[id]
	if seen && time.Since(last) < 10*time.Minute {
		b.mu.Unlock()
		return
	}
	b.strangers[id] = time.Now()
	b.mu.Unlock()
	// Logged as rarely as reported: otherwise a stranger could push the
	// admin's own entries out of the log by flooding the bot.
	b.host.Audit().Add(audit.Entry{Source: audit.SourceBot, Action: "unauthorized", Detail: detail + " " + text, OK: false, User: id})
	if b.host.Config().Alerts.Unauthorized {
		_ = b.SendText(b.t("alert.stranger", esc(who), id, esc(trimTo(text, 200))))
	}
}

// --- Notifier -----------------------------------------------------------------

func (b *Bot) bg() context.Context {
	b.mu.Lock()
	ctx := b.ctx
	b.mu.Unlock()
	if ctx != nil && ctx.Err() == nil {
		return ctx
	}
	return context.Background()
}

// SendText sends an HTML message to the admin.
func (b *Bot) SendText(text string) error {
	ctx, cancel := context.WithTimeout(b.bg(), 30*time.Second)
	defer cancel()
	_, err := b.c.SendMessage(ctx, b.admin, text, tg.SendOpts{NoPreview: true})
	return err
}

// SendPhoto sends an image to the admin.
func (b *Bot) SendPhoto(data []byte, name, caption string) error {
	ctx, cancel := context.WithTimeout(b.bg(), 2*time.Minute)
	defer cancel()
	_, err := b.c.SendFile(ctx, "sendPhoto", b.admin, tg.InputFile{Field: "photo", Name: name, Reader: bytes.NewReader(data)}, caption, tg.SendOpts{})
	return err
}

// SendFile sends a file from disk as a document.
func (b *Bot) SendFile(path, caption string) error {
	return b.sendPath("sendDocument", "document", path, caption)
}

// SendVideo sends an MP4 from disk.
func (b *Bot) SendVideo(path, caption string) error {
	return b.sendPath("sendVideo", "video", path, caption)
}

const maxBotUpload = 50 << 20

func (b *Bot) sendPath(method, field, path, caption string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.IsDir() {
		return errors.New(b.t("err.is_dir"))
	}
	if !st.Mode().IsRegular() {
		return errors.New(b.t("err.not_file")) // opening a pipe would hang
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if st.Size() > maxBotUpload {
		return errors.New(b.t("err.too_big", humanSize(st.Size())))
	}
	ctx, cancel := context.WithTimeout(b.bg(), 10*time.Minute)
	defer cancel()
	_, err = b.c.SendFile(ctx, method, b.admin, tg.InputFile{Field: field, Name: filepath.Base(path), Reader: f}, caption, tg.SendOpts{})
	return err
}

// Farewell is sent right before the computer powers off or sleeps.
func (b *Bot) Farewell(text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _ = b.c.SendMessage(ctx, b.admin, text, tg.SendOpts{})
}

// --- the chat lock (PIN in chat) -----------------------------------------------
//
// Chat controls are a fallback for the Mini App and keep its rule: nothing
// can be controlled until a PIN exists, and every action needs the chat
// unlocked with that PIN in the last few minutes. Face ID cannot be given in
// a chat, so chat controls need a PIN even when Face ID is set up.

// hasPIN reports whether a PIN is set.
func (b *Bot) hasPIN() bool { return b.host.Store().Secrets().PinHash != "" }

// chatReady reports whether chat controls are on and usable (a PIN exists).
// Otherwise the chat only opens the Mini App.
func (b *Bot) chatReady() bool { return b.chatControls() && b.hasPIN() }

// needsPIN reports whether the chat is locked: not unlocked with the PIN in
// the last few minutes.
func (b *Bot) needsPIN() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !time.Now().Before(b.elevated)
}

// Lock ends the chat's unlocked period and drops an action waiting for the
// PIN: after the PIN or Face ID changed, or every session was revoked.
func (b *Bot) Lock() {
	b.mu.Lock()
	b.elevated = time.Time{}
	b.awaitPIN = nil
	b.mu.Unlock()
}

// guard runs fn once the chat is unlocked, asking for the PIN first. Without
// a PIN it never runs fn. An empty label asks to unlock the chat as a whole.
func (b *Bot) guard(ctx context.Context, label string, fn func(ctx context.Context)) {
	if !b.hasPIN() {
		b.reply(ctx, b.t("chat.need_pin"))
		return
	}
	if !b.needsPIN() {
		fn(ctx)
		return
	}
	if locked, until := b.host.PINLimiter().Locked("chat"); locked {
		b.reply(ctx, b.t("pin.locked", until.Format("15:04")))
		return
	}
	b.mu.Lock()
	b.awaitPIN = &pendingAction{label: label, run: fn, expires: time.Now().Add(2 * time.Minute)}
	b.mu.Unlock()
	if label == "" {
		b.reply(ctx, b.t("chat.locked", b.host.Config().Security.ElevationMinutes))
		return
	}
	b.reply(ctx, b.t("pin.ask", esc(label)))
}

// checkPIN consumes a message while a PIN is awaited. It reports whether the
// message was taken as a PIN attempt.
func (b *Bot) checkPIN(ctx context.Context, m *tg.Message) bool {
	b.mu.Lock()
	p := b.awaitPIN
	if p == nil || time.Now().After(p.expires) {
		b.awaitPIN = nil
		b.mu.Unlock()
		return false
	}
	b.mu.Unlock()
	text := strings.TrimSpace(m.Text)
	if strings.HasPrefix(text, "/") {
		b.mu.Lock()
		b.awaitPIN = nil
		b.mu.Unlock()
		return false
	}
	// A PIN is 4–12 digits. Anything else (a file, a photo, words) is not a
	// guess: it is neither deleted nor counted against the PIN limit.
	if !looksLikePIN(text) {
		return false
	}
	// The PIN never stays in the chat history.
	_ = b.c.DeleteMessage(ctx, m.Chat.ID, m.MessageID)
	lim := b.host.PINLimiter()
	if locked, until := lim.Locked("chat"); locked {
		b.reply(ctx, b.t("pin.locked", until.Format("15:04")))
		return true
	}
	if !verifyPIN(text, b.host.Store().Secrets().PinHash) {
		if lim.Fail("chat") {
			b.host.SecurityEvent("bot", "PIN lockout after repeated wrong PINs in chat")
			b.mu.Lock()
			b.awaitPIN = nil
			b.mu.Unlock()
			_, until := lim.Locked("chat")
			b.reply(ctx, b.t("pin.locked", until.Format("15:04")))
		} else {
			b.host.SecurityEvent("bot", "wrong PIN in chat")
			b.reply(ctx, b.t("pin.wrong"))
		}
		return true
	}
	lim.Reset("chat")
	mins := b.host.Config().Security.ElevationMinutes
	b.mu.Lock()
	b.elevated = time.Now().Add(time.Duration(mins) * time.Minute)
	b.awaitPIN = nil
	b.mu.Unlock()
	b.host.Audit().Add(audit.Entry{Source: audit.SourceBot, Action: "pin.ok", OK: true})
	b.reply(ctx, b.t("pin.ok", mins))
	p.run(ctx)
	return true
}

// --- confirmations --------------------------------------------------------------

// confirm stores fn behind a one-time button and returns its callback data.
func (b *Bot) confirm(label string, fn func(ctx context.Context)) string {
	id := config.RandomHex(4)
	b.mu.Lock()
	b.pending[id] = pendingAction{label: label, run: fn, expires: time.Now().Add(3 * time.Minute)}
	b.mu.Unlock()
	return "cf:" + id
}

func (b *Bot) takeConfirm(id string) (pendingAction, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pending[id]
	delete(b.pending, id)
	if !ok || time.Now().After(p.expires) {
		return pendingAction{}, false
	}
	return p, true
}

// --- helpers ----------------------------------------------------------------------

func (b *Bot) reply(ctx context.Context, text string, markup ...any) *tg.Message {
	o := tg.SendOpts{NoPreview: true}
	if len(markup) > 0 && markup[0] != nil {
		o.Markup = markup[0]
	}
	m, err := b.c.SendMessage(ctx, b.admin, text, o)
	if err != nil {
		b.log.Warn("send failed", "err", err)
		return nil
	}
	return m
}

func (b *Bot) audit(action, detail string, err error) {
	core.Audit(b.host, audit.SourceBot, action, detail, err)
}

func (b *Bot) fail(ctx context.Context, err error) {
	b.reply(ctx, "⚠️ "+esc(i18n.Message(b.lang(), err)))
}
