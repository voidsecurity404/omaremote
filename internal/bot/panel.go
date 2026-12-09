package bot

import (
	"context"
	"os"

	"omaremote/internal/i18n"
	"omaremote/internal/tg"
)

// Mini App first. Unless chat controls are switched on as a fallback, the
// chat only opens the WebApp: screens, terminal, files, power and everything
// else live there, behind the PIN / Face ID lock. The chat keeps alerts.

func (b *Bot) chatControls() bool { return b.host.Config().Security.ChatControls }

func (b *Bot) deviceName() string {
	if n := b.host.Config().DeviceName; n != "" {
		return n
	}
	h, _ := os.Hostname()
	return h
}

// oldKeyboardKeys are the buttons of the reply keyboard older versions (and
// the chat fallback) keep under the message field.
var oldKeyboardKeys = []string{"kb.screenshot", "kb.status", "kb.power", "kb.menu"}

// legacyKeyboard holds the labels of the Uzbek keyboard the first version
// sent (Uzbek is no longer a language of the program).
var legacyKeyboard = []string{"📸 Skrinshot", "📊 Holat", "⚡ Quvvat", "🧰 Menyu"}

// fromOldKeyboard reports whether text is one of those buttons, in any
// language (the language may have changed since the keyboard was sent).
func fromOldKeyboard(text string) bool {
	for _, l := range legacyKeyboard {
		if text == l {
			return true
		}
	}
	for _, lang := range i18n.Languages {
		for _, k := range oldKeyboardKeys {
			if text == i18n.T(lang, k) {
				return true
			}
		}
	}
	return false
}

// openPanel answers any message with the button that opens the Mini App.
// /start, or a press on a leftover reply-keyboard button, also removes that
// keyboard.
func (b *Bot) openPanel(ctx context.Context, dropKeyboard bool) {
	if dropKeyboard {
		b.dropReplyKeyboard(ctx)
	}
	if u := b.host.WebAppURL(); u != "" {
		b.panelMessage(ctx, u)
		return
	}
	// The link is still being set up (or the tunnel is down): say so, and
	// send the button by itself once it is ready (see UpdateMenuButton).
	b.mu.Lock()
	b.panelWaiting = true
	b.mu.Unlock()
	b.reply(ctx, b.t("panel.preparing", esc(b.deviceName())))
}

func (b *Bot) panelMessage(ctx context.Context, url string) {
	b.reply(ctx, b.t("panel.intro", esc(b.deviceName())),
		kb(row(tg.InlineButton{Text: b.t("btn.webapp"), WebApp: &tg.WebAppInfo{URL: url}})))
}

// dropReplyKeyboard removes a persistent reply keyboard. Telegram removes one
// only together with a message, so send a tiny one and delete it at once.
func (b *Bot) dropReplyKeyboard(ctx context.Context) {
	m, err := b.c.SendMessage(ctx, b.admin, "…", tg.SendOpts{Markup: tg.ReplyKeyboardRemove{RemoveKeyboard: true}, Silent: true, Plain: true})
	if err == nil && m != nil && m.MessageID != 0 {
		_ = b.c.DeleteMessage(ctx, b.admin, m.MessageID)
	}
}
