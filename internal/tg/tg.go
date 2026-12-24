// Package tg is a small, dependency-free Telegram Bot API client covering the
// methods Omaremote uses. The base URL is configurable so tests can point it
// at a fake server (or a self-hosted Bot API server).
package tg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultAPI is Telegram's public Bot API endpoint.
const DefaultAPI = "https://api.telegram.org"

// APIError is an error reported by Telegram.
type APIError struct {
	Code        int
	Description string
	RetryAfter  int
	// foreign: the answer was not Telegram's (a captive portal, a proxy).
	foreign bool
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram: %d %s", e.Code, e.Description)
}

// IsUnauthorized reports a revoked or wrong token.
func IsUnauthorized(err error) bool {
	var e *APIError
	return errors.As(err, &e) && !e.foreign && (e.Code == 401 || e.Code == 404)
}

// IsConflict reports another getUpdates consumer or an active webhook.
func IsConflict(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Code == 409
}

// Client calls the Bot API.
type Client struct {
	token string
	base  string
	hc    *http.Client
}

// New creates a client. base may be empty for the public API.
func New(token, base string) *Client {
	if base == "" {
		base = DefaultAPI
	}
	return &Client{
		token: token,
		base:  strings.TrimRight(base, "/"),
		hc: &http.Client{
			Timeout: 0, // per-request contexts decide
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     90 * time.Second,
				TLSHandshakeTimeout: 15 * time.Second,
				ForceAttemptHTTP2:   true,
				// After a suspend or a network change the old connection is
				// silently dead. Without these pings requests keep going into
				// it, and the bot stays offline, until the kernel gives up
				// (about 15 minutes).
				HTTP2: &http.HTTP2Config{SendPingTimeout: 15 * time.Second, PingTimeout: 10 * time.Second},
			},
		},
	}
}

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

func (c *Client) endpoint(method string) string {
	return c.base + "/bot" + c.token + "/" + method
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.hc.Do(req)
	if err != nil {
		// Never leak the token through url.Error's message.
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("telegram request failed: %w", ue.Err)
		}
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return &APIError{Code: resp.StatusCode, Description: "unexpected response: " + http.StatusText(resp.StatusCode), foreign: true}
	}
	if !env.OK {
		e := &APIError{Code: env.ErrorCode, Description: env.Description}
		if env.Parameters != nil {
			e.RetryAfter = env.Parameters.RetryAfter
		}
		return e
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// Call invokes method with a JSON body.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	var body io.Reader = http.NoBody
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method), body)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		err = c.do(req, out)
		var ae *APIError
		if errors.As(err, &ae) && ae.Code == 429 && ae.RetryAfter > 0 && ae.RetryAfter <= 30 && attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(ae.RetryAfter) * time.Second):
			}
			if params != nil {
				b, _ := json.Marshal(params)
				body = bytes.NewReader(b)
			}
			continue
		}
		return err
	}
}

// InputFile is a file to upload.
type InputFile struct {
	Field    string // "photo", "document", "video"
	Name     string
	Reader   io.Reader
	MimeType string
}

// Upload invokes method with multipart form data, streaming the file.
func (c *Client) Upload(ctx context.Context, method string, fields map[string]string, file InputFile, out any) error {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		var err error
		defer func() { pw.CloseWithError(err) }()
		for k, v := range fields {
			if err = mw.WriteField(k, v); err != nil {
				return
			}
		}
		var part io.Writer
		part, err = mw.CreateFormFile(file.Field, file.Name)
		if err != nil {
			return
		}
		if _, err = io.Copy(part, file.Reader); err != nil {
			return
		}
		err = mw.Close()
	}()
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method), pr)
	if err != nil {
		pr.Close()
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return c.do(req, out)
}

// --- types -----------------------------------------------------------------

// User is a Telegram user or bot.
type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
	Language  string `json:"language_code,omitempty"`
}

// DisplayName is "First Last (@user)".
func (u *User) DisplayName() string {
	if u == nil {
		return ""
	}
	n := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if u.Username != "" {
		n += " (@" + u.Username + ")"
	}
	return n
}

// Chat is a conversation.
type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

// PhotoSize is one rendition of a photo.
type PhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FileSize int64  `json:"file_size"`
}

// Document is a generic file.
type Document struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
	FileSize int64  `json:"file_size"`
}

// Message is a chat message.
type Message struct {
	MessageID  int         `json:"message_id"`
	From       *User       `json:"from"`
	Chat       Chat        `json:"chat"`
	Date       int64       `json:"date"`
	Text       string      `json:"text"`
	Caption    string      `json:"caption"`
	Photo      []PhotoSize `json:"photo"`
	Document   *Document   `json:"document"`
	Video      *Document   `json:"video"`
	Audio      *Document   `json:"audio"`
	Voice      *Document   `json:"voice"`
	WebAppData *struct {
		Data string `json:"data"`
	} `json:"web_app_data"`
}

// CallbackQuery is an inline button press.
type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

// Update is one incoming event.
type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message"`
	EditedMessage *Message       `json:"edited_message"`
	CallbackQuery *CallbackQuery `json:"callback_query"`
}

// File is a downloadable file reference.
type File struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size"`
	FilePath string `json:"file_path"`
}

// WebAppInfo points a button at a WebApp URL.
type WebAppInfo struct {
	URL string `json:"url"`
}

// InlineButton is an inline keyboard button.
type InlineButton struct {
	Text         string      `json:"text"`
	CallbackData string      `json:"callback_data,omitempty"`
	URL          string      `json:"url,omitempty"`
	WebApp       *WebAppInfo `json:"web_app,omitempty"`
	CopyText     *struct {
		Text string `json:"text"`
	} `json:"copy_text,omitempty"`
}

// InlineKeyboard is an inline_keyboard reply markup.
type InlineKeyboard struct {
	InlineKeyboard [][]InlineButton `json:"inline_keyboard"`
}

// KeyboardButton is a reply keyboard button.
type KeyboardButton struct {
	Text   string      `json:"text"`
	WebApp *WebAppInfo `json:"web_app,omitempty"`
}

// ReplyKeyboard is a custom keyboard under the input field.
type ReplyKeyboard struct {
	Keyboard              [][]KeyboardButton `json:"keyboard"`
	ResizeKeyboard        bool               `json:"resize_keyboard"`
	IsPersistent          bool               `json:"is_persistent"`
	InputFieldPlaceholder string             `json:"input_field_placeholder,omitempty"`
}

// ReplyKeyboardRemove hides a persistent reply keyboard.
type ReplyKeyboardRemove struct {
	RemoveKeyboard bool `json:"remove_keyboard"`
}

// BotCommand is a /command shown in the menu.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// --- methods -----------------------------------------------------------------

// GetMe returns the bot's own user.
func (c *Client) GetMe(ctx context.Context) (*User, error) {
	var u User
	return &u, c.Call(ctx, "getMe", nil, &u)
}

// GetUpdates long-polls for updates.
func (c *Client) GetUpdates(ctx context.Context, offset int64, timeout int) ([]Update, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout+15)*time.Second)
	defer cancel()
	var ups []Update
	err := c.Call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeout,
		"allowed_updates": []string{"message", "callback_query"},
	}, &ups)
	return ups, err
}

// DeleteWebhook makes getUpdates usable.
func (c *Client) DeleteWebhook(ctx context.Context) error {
	return c.Call(ctx, "deleteWebhook", map[string]any{"drop_pending_updates": false}, nil)
}

// SendOpts are optional message parameters.
type SendOpts struct {
	Markup    any
	Silent    bool
	NoPreview bool
	ReplyTo   int
	Plain     bool // no HTML parsing
}

func (o SendOpts) apply(p map[string]any) {
	if !o.Plain {
		p["parse_mode"] = "HTML"
	}
	if o.Markup != nil {
		p["reply_markup"] = o.Markup
	}
	if o.Silent {
		p["disable_notification"] = true
	}
	if o.NoPreview {
		p["link_preview_options"] = map[string]any{"is_disabled": true}
	}
	if o.ReplyTo != 0 {
		p["reply_parameters"] = map[string]any{"message_id": o.ReplyTo, "allow_sending_without_reply": true}
	}
}

// SendMessage sends text. Should the HTML not parse (a value that was not
// escaped), it is sent again as plain text: a message with stray tags
// beats none at all.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string, o SendOpts) (*Message, error) {
	p := map[string]any{"chat_id": chatID, "text": text}
	o.apply(p)
	var m Message
	err := c.Call(ctx, "sendMessage", p, &m)
	if !o.Plain && isParseError(err) {
		p["text"] = PlainText(text)
		delete(p, "parse_mode")
		err = c.Call(ctx, "sendMessage", p, &m)
	}
	return &m, err
}

// isParseError reports whether Telegram refused a message's HTML.
func isParseError(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == 400 && strings.Contains(strings.ToLower(ae.Description), "parse entities")
}

// PlainText turns the small HTML subset the bot writes into plain text.
func PlainText(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>' && in:
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return html.UnescapeString(b.String())
}

// EditMessageText replaces a message's text (and keyboard).
func (c *Client) EditMessageText(ctx context.Context, chatID int64, msgID int, text string, o SendOpts) error {
	p := map[string]any{"chat_id": chatID, "message_id": msgID, "text": text}
	o.apply(p)
	delete(p, "disable_notification")
	delete(p, "reply_parameters")
	err := c.Call(ctx, "editMessageText", p, nil)
	if !o.Plain && isParseError(err) {
		p["text"] = PlainText(text)
		delete(p, "parse_mode")
		err = c.Call(ctx, "editMessageText", p, nil)
	}
	var ae *APIError
	if errors.As(err, &ae) && strings.Contains(ae.Description, "message is not modified") {
		return nil
	}
	return err
}

// EditReplyMarkup replaces only the inline keyboard.
func (c *Client) EditReplyMarkup(ctx context.Context, chatID int64, msgID int, markup any) error {
	p := map[string]any{"chat_id": chatID, "message_id": msgID}
	if markup != nil {
		p["reply_markup"] = markup
	} else {
		p["reply_markup"] = InlineKeyboard{InlineKeyboard: [][]InlineButton{}}
	}
	err := c.Call(ctx, "editMessageReplyMarkup", p, nil)
	var ae *APIError
	if errors.As(err, &ae) && strings.Contains(ae.Description, "message is not modified") {
		return nil
	}
	return err
}

// LeaveChat makes the bot leave a group or channel.
func (c *Client) LeaveChat(ctx context.Context, chatID int64) error {
	return c.Call(ctx, "leaveChat", map[string]any{"chat_id": chatID}, nil)
}

// DeleteMessage removes a message.
func (c *Client) DeleteMessage(ctx context.Context, chatID int64, msgID int) error {
	return c.Call(ctx, "deleteMessage", map[string]any{"chat_id": chatID, "message_id": msgID}, nil)
}

// AnswerCallback acknowledges a button press, optionally with a toast.
func (c *Client) AnswerCallback(ctx context.Context, id, text string, alert bool) error {
	p := map[string]any{"callback_query_id": id}
	if text != "" {
		p["text"] = text
		p["show_alert"] = alert
	}
	return c.Call(ctx, "answerCallbackQuery", p, nil)
}

// SendChatAction shows "uploading photo…" and similar.
func (c *Client) SendChatAction(ctx context.Context, chatID int64, action string) error {
	return c.Call(ctx, "sendChatAction", map[string]any{"chat_id": chatID, "action": action}, nil)
}

// SendFile uploads a photo, document, video or audio.
func (c *Client) SendFile(ctx context.Context, method string, chatID int64, f InputFile, caption string, o SendOpts) (*Message, error) {
	fields := map[string]string{"chat_id": strconv.FormatInt(chatID, 10)}
	if caption != "" {
		fields["caption"] = caption
		if !o.Plain {
			fields["parse_mode"] = "HTML"
		}
	}
	if o.Markup != nil {
		b, _ := json.Marshal(o.Markup)
		fields["reply_markup"] = string(b)
	}
	if o.Silent {
		fields["disable_notification"] = "true"
	}
	var m Message
	return &m, c.Upload(ctx, method, fields, f, &m)
}

// GetFile resolves a file id for download.
func (c *Client) GetFile(ctx context.Context, fileID string) (*File, error) {
	var f File
	return &f, c.Call(ctx, "getFile", map[string]any{"file_id": fileID}, &f)
}

// Download opens a file previously resolved with GetFile.
func (c *Client) Download(ctx context.Context, f *File) (io.ReadCloser, error) {
	if f.FilePath == "" || strings.Contains(f.FilePath, "..") {
		return nil, errors.New("telegram: file has no download path")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/file/bot"+c.token+"/"+f.FilePath, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("telegram download failed: %w", ue.Err)
		}
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("telegram download failed: %s", resp.Status)
	}
	return resp.Body, nil
}

// SetMyCommands sets the command menu for one chat.
func (c *Client) SetMyCommands(ctx context.Context, chatID int64, cmds []BotCommand, lang string) error {
	p := map[string]any{"commands": cmds, "scope": map[string]any{"type": "chat", "chat_id": chatID}}
	if lang != "" {
		p["language_code"] = lang
	}
	return c.Call(ctx, "setMyCommands", p, nil)
}

// DeleteDefaultCommands clears commands visible to everyone.
func (c *Client) DeleteDefaultCommands(ctx context.Context) error {
	return c.Call(ctx, "deleteMyCommands", map[string]any{"scope": map[string]any{"type": "default"}}, nil)
}

// SetMenuButton points one chat's menu button at a WebApp, or resets it to
// the command list when url is empty.
func (c *Client) SetMenuButton(ctx context.Context, chatID int64, text, url string) error {
	mb := map[string]any{"type": "commands"}
	if url != "" {
		mb = map[string]any{"type": "web_app", "text": text, "web_app": WebAppInfo{URL: url}}
	}
	return c.Call(ctx, "setChatMenuButton", map[string]any{"chat_id": chatID, "menu_button": mb}, nil)
}

// SetDescription sets the bot's short description (shown in its profile).
func (c *Client) SetDescription(ctx context.Context, short string) error {
	return c.Call(ctx, "setMyShortDescription", map[string]any{"short_description": short}, nil)
}
