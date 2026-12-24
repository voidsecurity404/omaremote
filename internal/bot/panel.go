package bot

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omaremote/internal/i18n"
	"omaremote/internal/paths"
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
	b.sendPanelButton(ctx, b.t("panel.intro", esc(b.deviceName())), url)
}

// panelButton is the keyboard of a message whose only button opens the panel.
func (b *Bot) panelButton(url string) *tg.InlineKeyboard {
	return kb(row(tg.InlineButton{Text: b.t("btn.webapp"), WebApp: &tg.WebAppInfo{URL: url}}))
}

// sendPanelButton sends text with the button that opens the panel, and
// remembers the message so its button can follow the link when it changes.
func (b *Bot) sendPanelButton(ctx context.Context, text, url string) {
	if m := b.reply(ctx, text, b.panelButton(url)); m != nil && m.MessageID != 0 {
		b.rememberPanelMessage(m.MessageID, url)
	}
}

// SendPanel sends the admin text with a button that opens the panel on tab.
func (b *Bot) SendPanel(text, tab string) error {
	ctx, cancel := context.WithTimeout(b.bg(), 30*time.Second)
	defer cancel()
	url := b.host.WebAppURL()
	o := tg.SendOpts{NoPreview: true}
	if url != "" {
		o.Markup = b.panelButton(url + "?tab=" + tab)
	}
	m, err := b.c.SendMessage(ctx, b.admin, text, o)
	if err == nil && url != "" && m != nil && m.MessageID != 0 {
		b.rememberPanelMessage(m.MessageID, url)
	}
	return err
}

// A quick tunnel gets a new name every time it starts, so the panel buttons
// already in the chat would open a dead link after a restart. Their message
// ids are kept on disk, and their buttons are moved to each new link.

const maxPanelMessages = 16

type panelMessages struct {
	URL string `json:"url"`
	IDs []int  `json:"ids"`
}

func panelMessagesFile() string { return filepath.Join(paths.StateDir(), "panel-messages.json") }

func (b *Bot) loadPanelMessages() panelMessages {
	var pm panelMessages
	if data, err := os.ReadFile(panelMessagesFile()); err == nil {
		_ = json.Unmarshal(data, &pm)
	}
	return pm
}

func (b *Bot) savePanelMessages(pm panelMessages) {
	if err := paths.EnsureDir(paths.StateDir()); err != nil {
		return
	}
	data, _ := json.Marshal(pm)
	tmp := panelMessagesFile() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, panelMessagesFile())
}

func (b *Bot) rememberPanelMessage(id int, url string) {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	pm := b.loadPanelMessages()
	ids := []int{id}
	for _, old := range pm.IDs {
		if old != id && len(ids) < maxPanelMessages {
			ids = append(ids, old)
		}
	}
	// The other buttons point at pm.URL; keep that so a later move still
	// covers them (moving is a no-op for buttons already on the new link).
	if pm.URL == "" {
		pm.URL = url
	}
	pm.IDs = ids
	b.savePanelMessages(pm)
}

// movePanelButtons points the remembered panel buttons at url.
func (b *Bot) movePanelButtons(ctx context.Context, url string) {
	if url == "" {
		return
	}
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	pm := b.loadPanelMessages()
	if pm.URL == url || len(pm.IDs) == 0 {
		if pm.URL != url {
			pm.URL = url
			b.savePanelMessages(pm)
		}
		return
	}
	keep := pm.IDs[:0]
	for _, id := range pm.IDs {
		err := b.c.EditReplyMarkup(ctx, b.admin, id, b.panelButton(url))
		var ae *tg.APIError
		if errors.As(err, &ae) && gone(ae.Description) {
			continue // deleted by the admin, or too old to edit
		}
		if err != nil && ctx.Err() != nil {
			return // try again with the next link change
		}
		keep = append(keep, id)
	}
	pm.URL, pm.IDs = url, keep
	b.savePanelMessages(pm)
}

// gone reports whether Telegram says a message can no longer be edited.
func gone(desc string) bool {
	d := strings.ToLower(desc)
	return strings.Contains(d, "not found") || strings.Contains(d, "can't be edited") || strings.Contains(d, "message_id_invalid")
}

// dropReplyKeyboard removes a persistent reply keyboard. Telegram removes one
// only together with a message, so send a tiny one and delete it at once.
func (b *Bot) dropReplyKeyboard(ctx context.Context) {
	m, err := b.c.SendMessage(ctx, b.admin, "…", tg.SendOpts{Markup: tg.ReplyKeyboardRemove{RemoveKeyboard: true}, Silent: true, Plain: true})
	if err == nil && m != nil && m.MessageID != 0 {
		_ = b.c.DeleteMessage(ctx, b.admin, m.MessageID)
	}
}
