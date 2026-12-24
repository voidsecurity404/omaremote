package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"omaremote/internal/auth"
	"omaremote/internal/config"
	"omaremote/internal/control"
	"omaremote/internal/faketg"
	"omaremote/internal/i18n"
	"omaremote/internal/paths"
)

const (
	testToken = "123456789:AAH-integration_test_token_0123456789"
	admin     = int64(4242)
	stranger  = int64(5555)
)

type env struct {
	t     *testing.T
	app   *App
	fake  *faketg.Server
	base  string // http://addr/<secret>
	addr  string
	home  string
	since int
}

// testLog shows the daemon's errors with a failed test.
type testLog struct{ t *testing.T }

func (l testLog) Write(b []byte) (int, error) {
	if l.t.Context().Err() == nil {
		l.t.Logf("daemon: %s", bytes.TrimSpace(b))
	}
	return len(b), nil
}

func freePort(t *testing.T) string {
	// Below the range the system hands out by itself: between here and the
	// daemon's own Listen, a connection of another test could take such a port.
	for i := 0; i < 50; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(20000+rand.IntN(12000)))
		if err == nil {
			defer l.Close()
			return l.Addr().String()
		}
	}
	t.Fatal("no free port")
	return ""
}

// start boots a real daemon against a fake Telegram, isolated in a temp home.
// Nothing leaves the machine: the "public" URL is an unroutable loopback port.
func start(t *testing.T) *env {
	t.Helper()
	home, err := os.MkdirTemp("", "omr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("OMAREMOTE_HOME", home)

	fake := faketg.New(testToken)
	tgSrv := httptest.NewServer(fake)
	t.Cleanup(tgSrv.Close)

	store, err := config.Open(paths.ConfigDir())
	if err != nil {
		t.Fatal(err)
	}
	listen := freePort(t)
	if _, err := store.Update(func(c *config.Config) error {
		c.AdminID = admin
		c.Language = "en"
		c.Autostart = true
		c.TelegramAPI = tgSrv.URL
		c.Tunnel = config.TunnelConfig{Provider: config.TunnelManual, PublicURL: "https://127.0.0.1:1", ListenAddr: listen}
		c.Privacy = config.PrivacyConfig{} // no desktop notifications from tests
		c.Alerts.ForwardNotifications = false
		c.Alerts.Unauthorized = true
		c.Security.AllowShellInChat = true
		c.Files.UploadDir = filepath.Join(home, "uploads")
		c.Claude.Enabled = false // never start the real one from tests
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSecrets(func(s *config.Secrets) error { s.BotToken = testToken; return nil }); err != nil {
		t.Fatal(err)
	}

	app, err := New(slog.New(slog.NewTextHandler(testLog{t}, &slog.HandlerOptions{Level: slog.LevelError})))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = app.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop within 5s")
		}
	})

	e := &env{t: t, app: app, fake: fake, home: home}
	// The bot is up once it has registered its commands.
	if _, ok := fake.WaitFor(0, 10*time.Second, func(c faketg.Call) bool { return c.Method == "setMyCommands" }); !ok {
		t.Fatal("bot never called setMyCommands")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		app.mu.Lock()
		addr := app.webAddr
		app.mu.Unlock()
		if addr != "" {
			e.addr = addr
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("web server never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.base = "http://" + e.addr + "/" + store.Secrets().PathSecret
	e.since = fake.LastSeq()
	return e
}

// sent waits for a sendMessage to chat whose text contains want.
func (e *env) sent(chat int64, want string, timeout time.Duration) faketg.Call {
	e.t.Helper()
	c, ok := e.fake.WaitFor(e.since, timeout, func(c faketg.Call) bool {
		return (c.Method == "sendMessage" || c.Method == "editMessageText") && chatID(c) == chat && strings.Contains(fmt.Sprint(c.Params["text"]), want)
	})
	if !ok {
		var got []string
		for _, c := range e.fake.Calls(e.since) {
			got = append(got, c.Method+":"+fmt.Sprint(c.Params["chat_id"])+":"+trim(fmt.Sprint(c.Params["text"])))
		}
		e.t.Fatalf("no message to %d containing %q; calls: %v", chat, want, got)
	}
	e.since = c.Seq
	return c
}

func trim(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

func chatID(c faketg.Call) int64 {
	switch v := c.Params["chat_id"].(type) {
	case float64:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

// lastCommands returns the command names from the latest setMyCommands.
func lastCommands(f *faketg.Server) []string {
	var names []string
	for _, c := range f.Calls(0) {
		if c.Method != "setMyCommands" {
			continue
		}
		names = names[:0]
		var cmds []map[string]any
		switch v := c.Params["commands"].(type) {
		case string:
			_ = json.Unmarshal([]byte(v), &cmds)
		case []any:
			b, _ := json.Marshal(v)
			_ = json.Unmarshal(b, &cmds)
		}
		for _, cmd := range cmds {
			names = append(names, fmt.Sprint(cmd["command"]))
		}
	}
	return names
}

func hasWebAppButton(c faketg.Call) bool {
	b, _ := json.Marshal(c.Params["reply_markup"])
	return bytes.Contains(b, []byte(`"web_app"`)) && bytes.Contains(b, []byte(`https://127.0.0.1:1/`))
}

func TestBotEndToEnd(t *testing.T) {
	e := start(t)

	t.Run("chat only opens the mini app by default", func(t *testing.T) {
		if cmds := lastCommands(e.fake); len(cmds) != 1 || cmds[0] != "start" {
			t.Fatalf("command menu = %v, want only start", cmds)
		}
		mark := e.fake.LastSeq()
		e.fake.Text(admin, "/start")
		// The test tunnel needs ~20 s to be ready: the bot says so, then
		// sends the panel button by itself once the link works.
		e.sent(admin, "Setting up a secure link", 5*time.Second)
		c := e.sent(admin, "remote control", 30*time.Second)
		if !hasWebAppButton(c) {
			t.Fatalf("panel message has no Mini App button: %v", c.Params["reply_markup"])
		}
		// The old persistent keyboard is removed with a message deleted at once.
		removed := false
		for _, c := range e.fake.Calls(mark) {
			if c.Method == "sendMessage" && strings.Contains(fmt.Sprint(c.Params["reply_markup"]), "remove_keyboard") {
				removed = true
			}
		}
		if !removed {
			t.Fatal("reply keyboard was not removed")
		}
		if _, ok := e.fake.WaitFor(mark, time.Second, func(c faketg.Call) bool { return c.Method == "deleteMessage" }); !ok {
			t.Fatal("keyboard-removal message was not deleted")
		}
		// Any other message, even a chat command, just offers the panel.
		mark = e.fake.LastSeq()
		e.fake.Text(admin, "/status")
		c = e.sent(admin, "remote control", 5*time.Second)
		if !hasWebAppButton(c) {
			t.Fatal("no Mini App button for /status")
		}
		for _, c := range e.fake.Calls(mark) {
			if strings.Contains(fmt.Sprint(c.Params["text"]), "CPU") {
				t.Fatal("chat command ran while chat controls are off")
			}
		}
		// A press on a leftover reply-keyboard button also removes it.
		mark = e.fake.LastSeq()
		e.fake.Text(admin, i18n.T("uz", "kb.screenshot"))
		e.sent(admin, "remote control", 5*time.Second)
		if _, ok := e.fake.WaitFor(mark, 2*time.Second, func(c faketg.Call) bool {
			return c.Method == "sendMessage" && strings.Contains(fmt.Sprint(c.Params["reply_markup"]), "remove_keyboard")
		}); !ok {
			t.Fatal("old keyboard button did not remove the keyboard")
		}
		// Buttons left in old messages only point to the panel.
		mark = e.fake.LastSeq()
		e.fake.Callback(admin, "ss:all")
		ack, ok := e.fake.WaitFor(mark, 5*time.Second, func(c faketg.Call) bool { return c.Method == "answerCallbackQuery" })
		if !ok || ack.Params["show_alert"] != true {
			t.Fatalf("old button answer = %v", ack.Params)
		}
		time.Sleep(300 * time.Millisecond)
		for _, c := range e.fake.Calls(mark) {
			if c.Method == "sendPhoto" || c.Method == "sendDocument" {
				t.Fatal("old button took a screenshot")
			}
		}
	})

	t.Run("chat controls without a PIN stay off", func(t *testing.T) {
		// Switching them on needs a PIN...
		c, err := control.Dial()
		if err != nil {
			t.Fatal(err)
		}
		err = c.Call("set", map[string]any{"key": "chat_controls", "value": true}, nil, 3*time.Second)
		c.Close()
		if err == nil || !strings.Contains(err.Error(), "PIN") {
			t.Fatalf("chat controls switched on without a PIN: %v", err)
		}
		// ...and a config that has them on anyway (older version, PIN
		// cleared since) still controls nothing from the chat.
		mark := e.fake.LastSeq()
		if _, err := e.app.Store().Update(func(c *config.Config) error { c.Security.ChatControls = true; return nil }); err != nil {
			t.Fatal(err)
		}
		e.app.SettingsChanged()
		if _, ok := e.fake.WaitFor(mark, 5*time.Second, func(c faketg.Call) bool { return c.Method == "setMyCommands" }); !ok {
			t.Fatal("command menu was not refreshed")
		}
		if cmds := lastCommands(e.fake); len(cmds) != 1 || cmds[0] != "start" {
			t.Fatalf("command menu = %v, want only start", cmds)
		}
		e.since = e.fake.LastSeq()
		e.fake.Text(admin, "/status")
		e.sent(admin, "need a PIN", 5*time.Second)
		e.sent(admin, "remote control", 5*time.Second)
		e.fake.Text(admin, "/sh echo nopin-$((40+2))")
		e.fake.Callback(admin, "ss:all")
		ack, ok := e.fake.WaitFor(e.since, 5*time.Second, func(c faketg.Call) bool { return c.Method == "answerCallbackQuery" })
		if !ok || ack.Params["show_alert"] != true || !strings.Contains(fmt.Sprint(ack.Params["text"]), "PIN") {
			t.Fatalf("button answer = %v", ack.Params)
		}
		time.Sleep(time.Second)
		for _, c := range e.fake.Calls(e.since) {
			text := fmt.Sprint(c.Params["text"]) + fmt.Sprint(c.Params["caption"])
			if c.Method == "sendPhoto" || c.Method == "sendDocument" || strings.Contains(text, "CPU") || strings.Contains(text, "nopin-42") {
				t.Fatalf("chat ran an action without a PIN: %s %s", c.Method, text)
			}
		}
	})

	t.Run("stranger is ignored and reported", func(t *testing.T) {
		mark := e.fake.LastSeq()
		e.fake.Text(stranger, "/sh id")
		e.sent(admin, strconv.FormatInt(stranger, 10), 5*time.Second)
		time.Sleep(500 * time.Millisecond)
		for _, c := range e.fake.Calls(mark) {
			if chatID(c) == stranger {
				t.Fatalf("stranger got a %s", c.Method)
			}
		}
		// A second message within 10 minutes is not reported again (no spam).
		mark = e.fake.LastSeq()
		e.fake.Text(stranger, "hello?")
		time.Sleep(700 * time.Millisecond)
		for _, c := range e.fake.Calls(mark) {
			if c.Method == "sendMessage" {
				t.Fatalf("unexpected %s to %d: %v", c.Method, chatID(c), c.Params["text"])
			}
		}
		// A group chat with the admin inside is not the admin's private chat.
		e.fake.Push(map[string]any{"message": map[string]any{
			"message_id": 9, "date": time.Now().Unix(),
			"from": map[string]any{"id": admin, "first_name": "Admin"},
			"chat": map[string]any{"id": -100123, "type": "group"},
			"text": "/sh id",
		}})
		time.Sleep(700 * time.Millisecond)
		left := false
		for _, c := range e.fake.Calls(mark) {
			if chatID(c) != -100123 {
				continue
			}
			if c.Method != "leaveChat" {
				t.Fatalf("bot answered in a group: %s", c.Method)
			}
			left = true
		}
		if !left {
			t.Fatal("bot stayed in a group someone added it to")
		}
	})

	t.Run("chat with a PIN is locked until the PIN is given", func(t *testing.T) {
		hash, err := auth.HashPIN("2580")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.app.Store().UpdateSecrets(func(s *config.Secrets) error { s.PinHash = hash; return nil }); err != nil {
			t.Fatal(err)
		}
		mark := e.fake.LastSeq()
		e.app.FactorsChanged()
		if _, ok := e.fake.WaitFor(mark, 5*time.Second, func(c faketg.Call) bool { return c.Method == "setMyCommands" }); !ok {
			t.Fatal("command menu was not refreshed")
		}
		if cmds := lastCommands(e.fake); len(cmds) < 10 {
			t.Fatalf("command menu = %v", cmds)
		}
		// Every action waits for the PIN, even reading the status.
		e.since = e.fake.LastSeq()
		e.fake.Text(admin, "/status")
		e.sent(admin, "locked", 5*time.Second)
		for _, c := range e.fake.Calls(e.since) {
			if strings.Contains(fmt.Sprint(c.Params["text"]), "CPU") {
				t.Fatal("status shown before the PIN")
			}
		}
		pinMark := e.fake.LastSeq()
		e.fake.Text(admin, "1111")
		e.sent(admin, "Wrong PIN", 5*time.Second)
		if _, ok := e.fake.WaitFor(pinMark, time.Second, func(c faketg.Call) bool { return c.Method == "deleteMessage" }); !ok {
			t.Fatal("PIN message was not deleted")
		}
		e.fake.Text(admin, "2580")
		e.sent(admin, "Unlocked", 5*time.Second)
		e.sent(admin, "CPU", 8*time.Second)
		// Unlocked: the next action runs at once.
		e.since = e.fake.LastSeq()
		e.fake.Text(admin, "/sh echo omr-$((40+2))")
		e.sent(admin, "omr-42", 10*time.Second)
		// Messages run in the order they were sent: a cd lands before the
		// command typed right after it.
		dir := t.TempDir()
		e.since = e.fake.LastSeq()
		e.fake.Text(admin, "/sh cd "+dir)
		e.fake.Text(admin, "/sh pwd")
		pwd := e.sent(admin, "<pre>", 10*time.Second)
		if !strings.Contains(fmt.Sprint(pwd.Params["text"]), dir) {
			t.Fatalf("pwd after cd ran in the wrong directory: %v", pwd.Params["text"])
		}
		// Shell mode ends when the chat locks; a PIN sent with nothing waiting
		// for it unlocks the chat, is deleted, and never reaches the shell.
		e.fake.Text(admin, "/sh")
		e.sent(admin, "Shell mode", 5*time.Second)
		e.app.FactorsChanged()
		pinMark = e.fake.LastSeq()
		e.fake.Text(admin, "2580")
		e.sent(admin, "Unlocked", 5*time.Second)
		if _, ok := e.fake.WaitFor(pinMark, time.Second, func(c faketg.Call) bool { return c.Method == "deleteMessage" }); !ok {
			t.Fatal("PIN sent to a locked chat was not deleted")
		}
		time.Sleep(500 * time.Millisecond)
		for _, c := range e.fake.Calls(pinMark) {
			if c.Method == "sendMessage" && strings.Contains(fmt.Sprint(c.Params["text"]), "2580") {
				t.Fatalf("the PIN was echoed: %v", c.Params["text"])
			}
		}
		// A changed factor locks the chat again; a button press then waits
		// for the PIN too.
		e.app.FactorsChanged()
		e.since = e.fake.LastSeq()
		e.fake.Callback(admin, "st")
		ack, ok := e.fake.WaitFor(e.since, 5*time.Second, func(c faketg.Call) bool { return c.Method == "answerCallbackQuery" })
		if !ok || !strings.Contains(fmt.Sprint(ack.Params["text"]), "Locked") {
			t.Fatalf("locked button answer = %v", ack.Params)
		}
		e.sent(admin, "locked", 5*time.Second)
		e.fake.Text(admin, "2580")
		e.sent(admin, "CPU", 8*time.Second)
	})

	t.Run("webapp", func(t *testing.T) { testWeb(t, e) })
	t.Run("russian or english, picked by the admin", func(t *testing.T) { testLanguages(t, e) })
	t.Run("control socket", func(t *testing.T) {
		c, err := control.Dial()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var st struct {
			Enabled  bool   `json:"enabled"`
			BotState string `json:"bot_state"`
			AdminID  int64  `json:"admin_id"`
		}
		if err := c.Call("status", nil, &st, 3*time.Second); err != nil {
			t.Fatal(err)
		}
		if !st.Enabled || st.BotState != "online" || st.AdminID != admin {
			t.Fatalf("status = %+v", st)
		}
		if err := c.Call("set", map[string]any{"key": "tunnel_provider", "value": "pigeon"}, nil, 3*time.Second); err == nil {
			t.Fatal("bad provider accepted over control socket")
		}
	})
}

func testWeb(t *testing.T, e *env) {
	hc := &http.Client{Timeout: 15 * time.Second}
	do := func(method, path, token string, body any) (int, map[string]any, []byte) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, e.base+path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return res.StatusCode, m, raw
	}
	initData := func(user int64) string {
		return auth.SignInitData(testToken, map[string]string{
			"auth_date": strconv.FormatInt(time.Now().Unix(), 10),
			"user":      fmt.Sprintf(`{"id":%d,"first_name":"T"}`, user),
		})
	}

	// The secret prefix is required.
	res, err := hc.Get("http://" + e.addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unprefixed path = %d", res.StatusCode)
	}
	res, err = hc.Get(e.base + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.Contains(page, []byte("telegram-web-app.js")) {
		t.Fatalf("index = %d", res.StatusCode)
	}
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors") || !strings.Contains(csp, "telegram.org") {
		t.Fatalf("CSP = %q", csp)
	}

	if code, _, _ := do("POST", "/api/auth", "", map[string]string{"init_data": initData(stranger)}); code != http.StatusForbidden {
		t.Fatalf("stranger auth = %d", code)
	}
	forged := strings.Replace(initData(admin), "hash=", "hash=00", 1)
	if code, _, _ := do("POST", "/api/auth", "", map[string]string{"init_data": forged}); code < 400 {
		t.Fatalf("forged auth = %d", code)
	}
	if code, _, _ := do("GET", "/api/system", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("no token = %d", code)
	}
	if code, _, _ := do("GET", "/api/system", "bogus", nil); code != http.StatusUnauthorized {
		t.Fatalf("bad token = %d", code)
	}

	code, me, raw := do("POST", "/api/auth", "", map[string]string{"init_data": initData(admin)})
	if code != 200 {
		t.Fatalf("admin auth = %d %s", code, raw)
	}
	tok, _ := me["token"].(string)
	if tok == "" || me["second_factor"] != true || me["elevated"] != false || me["unlocked"] != false || me["setup_required"] != false {
		t.Fatalf("me = %v", me)
	}

	// A new session is locked: nothing but unlocking works.
	for _, path := range []string{"/api/system", "/api/status", "/api/screenshot", "/api/files?path=" + e.home, "/api/settings"} {
		code, m, _ := do("GET", path, tok, nil)
		if code != http.StatusForbidden || m["error"] != "locked" {
			t.Fatalf("%s while locked = %d %v", path, code, m)
		}
	}
	if code, _, _ := do("POST", "/api/exec", tok, map[string]string{"command": "id"}); code != http.StatusForbidden {
		t.Fatalf("exec while locked = %d", code)
	}
	if code, _, _ := do("POST", "/api/pin", tok, map[string]string{"pin": "9999"}); code != http.StatusForbidden {
		t.Fatalf("PIN change while locked = %d", code)
	}
	screenWS := "ws://" + e.addr + strings.TrimPrefix(e.base, "http://"+e.addr) + "/api/ws/screen"
	wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
	if _, _, err := websocket.Dial(wctx, screenWS, &websocket.DialOptions{Subprotocols: []string{"omaremote", tok}}); err == nil {
		t.Fatal("live screen opened while locked")
	}
	wcancel()
	if code, _, _ := do("POST", "/api/elevate", tok, map[string]string{"pin": "0000"}); code < 400 {
		t.Fatalf("wrong PIN unlocked (%d)", code)
	}
	code, m, raw := do("POST", "/api/elevate", tok, map[string]string{"pin": "2580"})
	if code != 200 || m["elevated"] != true || m["unlocked"] != true {
		t.Fatalf("unlock = %d %s", code, raw)
	}
	if code, _, raw := do("GET", "/api/system", tok, nil); code != 200 || !bytes.Contains(raw, []byte(`"cpu"`)) {
		t.Fatalf("system after unlock = %d", code)
	}
	// The only lock cannot be removed from the panel.
	if code, m, _ := do("DELETE", "/api/pin", tok, nil); code != http.StatusConflict || m["error"] != "last_factor" {
		t.Fatalf("removing the only lock = %d %v", code, m)
	}

	if err := os.WriteFile(filepath.Join(e.home, "hello.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, raw = do("GET", "/api/files?path="+e.home, tok, nil)
	if code != 200 || !bytes.Contains(raw, []byte("hello.txt")) {
		t.Fatalf("files = %d %s", code, raw)
	}
	code, m, raw = do("POST", "/api/exec", tok, map[string]string{"command": "echo web-$((6*7))"})
	if code != 200 || !strings.Contains(fmt.Sprint(m["output"]), "web-42") {
		t.Fatalf("exec = %d %s", code, raw)
	}

	// One-time download link.
	code, m, raw = do("POST", "/api/files/link", tok, map[string]string{"path": filepath.Join(e.home, "hello.txt")})
	if code != 200 {
		t.Fatalf("link = %d %s", code, raw)
	}
	link := "http://" + e.addr + fmt.Sprint(m["url"])
	for i, want := range []int{200, 404} {
		res, err := hc.Get(link)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want || (i == 0 && string(b) != "hi") {
			t.Fatalf("download #%d = %d %q", i+1, res.StatusCode, b)
		}
	}

	// Path traversal outside the filesystem root is not a thing, but junk must fail cleanly.
	if code, _, _ := do("GET", "/api/files?path=/definitely/not/here", tok, nil); code < 400 {
		t.Fatalf("missing dir = %d", code)
	}

	// Terminal over WebSocket.
	code, m, raw = do("POST", "/api/terminals", tok, map[string]int{"cols": 80, "rows": 24})
	if code != 200 {
		t.Fatalf("terminal create = %d %s", code, raw)
	}
	id := fmt.Sprint(m["id"])
	wsURL := "ws://" + e.addr + strings.TrimPrefix(e.base, "http://"+e.addr) + "/api/ws/terminal/" + id
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"omaremote", "wrong"}}); err == nil {
		t.Fatal("websocket accepted a bad token")
	}
	// Through the tunnel the browser's Origin is the public host while Host
	// is the local address (cloudflared --http-host-header): that must be
	// accepted, and any other site refused.
	tunnelOrigin := http.Header{"Origin": {"https://127.0.0.1:1"}}
	pc, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"omaremote", tok}, HTTPHeader: tunnelOrigin})
	if err != nil {
		t.Fatalf("websocket from the public origin refused: %v", err)
	}
	pc.Close(websocket.StatusNormalClosure, "")
	if _, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"omaremote", tok}, HTTPHeader: http.Header{"Origin": {"https://evil.example"}}}); err == nil {
		t.Fatal("websocket accepted a foreign origin")
	}
	pageRes, err := hc.Get(e.base + "/")
	if err != nil {
		t.Fatal(err)
	}
	pageRes.Body.Close()
	if csp := pageRes.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "wss://127.0.0.1:1") {
		t.Fatalf("CSP does not allow the public WebSocket host: %s", csp)
	}
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"omaremote", tok}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte("echo term-2\"\"3\r")); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for !strings.Contains(out.String(), "term-23") {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("terminal read: %v (got %q)", err, out.String())
		}
		if typ == websocket.MessageBinary {
			out.Write(b)
			// Answer "Primary Device Attributes" like xterm.js would, so a
			// shell that asks (fish 4) does not wait for a reply.
			if bytes.Contains(b, []byte("\x1b[0c")) || bytes.Contains(b, []byte("\x1b[c")) {
				_ = conn.Write(ctx, websocket.MessageBinary, []byte("\x1b[?1;2c"))
			}
		}
	}
	conn.Close(websocket.StatusNormalClosure, "")
	if code, _, _ := do("DELETE", "/api/terminals/"+id, tok, nil); code != 200 {
		t.Fatalf("terminal delete = %d", code)
	}

	// Without any lock the panel must create a PIN before anything else.
	if err := e.app.Store().UpdateSecrets(func(s *config.Secrets) error { s.PinHash = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	code, me, _ = do("POST", "/api/auth", "", map[string]string{"init_data": initData(admin)})
	fresh, _ := me["token"].(string)
	if code != 200 || me["setup_required"] != true || me["unlocked"] != false {
		t.Fatalf("me without a lock = %d %v", code, me)
	}
	if code, m, _ := do("GET", "/api/system", fresh, nil); code != http.StatusForbidden || m["error"] != "setup_required" {
		t.Fatalf("system without a lock = %d %v", code, m)
	}
	if code, _, _ := do("POST", "/api/pin", fresh, map[string]string{"pin": "12"}); code < 400 {
		t.Fatalf("too-short PIN accepted (%d)", code)
	}
	code, m, raw = do("POST", "/api/pin", fresh, map[string]string{"pin": "2580"})
	if code != 200 || m["unlocked"] != true || m["setup_required"] != false {
		t.Fatalf("first PIN = %d %s", code, raw)
	}
	if code, _, _ := do("GET", "/api/system", fresh, nil); code != 200 {
		t.Fatalf("system after creating the PIN = %d", code)
	}

	// Setting a PIN signed the other session out.
	if code, _, _ := do("GET", "/api/me", tok, nil); code != http.StatusUnauthorized {
		t.Fatalf("other session survived a PIN change (%d)", code)
	}
	// Revoking sessions logs the panel out.
	if code, _, _ := do("DELETE", "/api/sessions/all", fresh, nil); code != 200 {
		t.Fatalf("revoke all = %d", code)
	}
	if code, _, _ := do("GET", "/api/system", fresh, nil); code != http.StatusUnauthorized {
		t.Fatalf("revoked token still works (%d)", code)
	}
}

// testLanguages: the program speaks Russian or English, whichever the admin
// picked (never the Telegram app's language), and nothing else is accepted.
func testLanguages(t *testing.T, e *env) {
	setLang := func(lang string) {
		t.Helper()
		if _, err := e.app.Store().Update(func(c *config.Config) error { c.Language = lang; return nil }); err != nil {
			t.Fatal(err)
		}
		e.app.SettingsChanged()
	}
	if _, err := e.app.Store().Update(func(c *config.Config) error { c.Security.ChatControls = false; return nil }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { setLang("en") })

	// Russian picked: an English Telegram app still gets Russian.
	mark := e.fake.LastSeq()
	setLang("ru")
	ruMenu := i18n.T("ru", "menu.button")
	if _, ok := e.fake.WaitFor(mark, 5*time.Second, func(c faketg.Call) bool {
		return c.Method == "setChatMenuButton" && strings.Contains(fmt.Sprint(c.Params["menu_button"]), ruMenu)
	}); !ok {
		t.Fatal("menu button was not renamed in Russian")
	}
	e.fake.Push(map[string]any{"message": map[string]any{
		"message_id": 77, "date": time.Now().Unix(),
		"from": map[string]any{"id": admin, "first_name": "Admin", "language_code": "en"},
		"chat": map[string]any{"id": admin, "type": "private"},
		"text": "/start",
	}})
	e.sent(admin, "удалённое управление", 5*time.Second)
	if st := e.app.Status(); st.Language != "ru" {
		t.Fatalf("status language = %q", st.Language)
	}

	hc := &http.Client{Timeout: 10 * time.Second}
	call := func(method, path, token string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, e.base+path, rd)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(res.Body).Decode(&m)
		return res.StatusCode, m
	}
	login := func(tgLang, want string) string {
		t.Helper()
		data := auth.SignInitData(testToken, map[string]string{
			"auth_date": strconv.FormatInt(time.Now().Unix(), 10),
			"user":      fmt.Sprintf(`{"id":%d,"first_name":"T","language_code":%q}`, admin, tgLang),
		})
		code, me := call("POST", "/api/auth", "", map[string]string{"init_data": data})
		if code != 200 || me["language"] != want {
			t.Fatalf("login from a %s Telegram = %d, language %v, want %s", tgLang, code, me["language"], want)
		}
		return fmt.Sprint(me["token"])
	}
	tok := login("en", "ru")
	if _, m := call("GET", "/api/system", tok, nil); m["message"] != i18n.T("ru", "err.locked") {
		t.Fatalf("locked message in Russian = %v", m["message"])
	}
	if code, m := call("POST", "/api/elevate", tok, map[string]string{"pin": "0000"}); code < 400 || m["message"] != i18n.T("ru", "err.wrong_pin") {
		t.Fatalf("wrong PIN in Russian = %d %v", code, m)
	}

	// English picked: a Russian Telegram app gets English.
	setLang("en")
	tok = login("ru", "en")
	if _, m := call("GET", "/api/system", tok, nil); m["message"] != i18n.T("en", "err.locked") {
		t.Fatalf("locked message in English = %v", m["message"])
	}

	// Uzbek and auto are not languages of the program any more.
	if code, m := call("POST", "/api/elevate", tok, map[string]string{"pin": "2580"}); code != 200 {
		t.Fatalf("unlock = %d %v", code, m)
	}
	_, settings := call("GET", "/api/settings", tok, nil)
	for _, bad := range []string{"uz", "auto"} {
		settings["language"] = bad
		if code, _ := call("PUT", "/api/settings", tok, settings); code < 400 {
			t.Fatalf("settings accepted language %q", bad)
		}
	}
	if got := e.app.Store().Get().Language; got != "en" {
		t.Fatalf("language after refused changes = %q", got)
	}
	settings["language"] = "ru"
	if code, m := call("PUT", "/api/settings", tok, settings); code != 200 || m["language"] != "ru" {
		t.Fatalf("switching to Russian = %d %v", code, m)
	}
}

// TestMenuButtonFollowsLink: a failed setChatMenuButton is retried (no
// network at boot, a DNS hiccup when the tunnel restarts), and the panel
// buttons already in the chat are moved to a new link.
func TestMenuButtonFollowsLink(t *testing.T) {
	e := start(t)
	e.fake.Text(admin, "/start")
	// The test link takes ~20 s to be ready; the panel button follows then.
	if _, ok := e.fake.WaitFor(e.since, 40*time.Second, func(c faketg.Call) bool {
		return c.Method == "sendMessage" && hasWebAppButton(c)
	}); !ok {
		t.Fatal("no panel message")
	}
	e.since = e.fake.LastSeq()

	const next = "https://next-link.example/secret/"
	e.fake.FailNext("setChatMenuButton", 1)
	e.app.mu.Lock()
	b := e.app.bot
	e.app.mu.Unlock()
	b.UpdateMenuButton(next)

	isMenu := func(c faketg.Call) bool {
		return c.Method == "setChatMenuButton" && strings.Contains(fmt.Sprint(c.Params["menu_button"]), next)
	}
	if _, ok := e.fake.WaitFor(e.since, 10*time.Second, func(c faketg.Call) bool { return isMenu(c) && c.Failed }); !ok {
		t.Fatal("menu button was not tried")
	}
	if _, ok := e.fake.WaitFor(e.since, 20*time.Second, func(c faketg.Call) bool { return isMenu(c) && !c.Failed }); !ok {
		t.Fatal("failed menu button update was not retried")
	}
	if _, ok := e.fake.WaitFor(e.since, 10*time.Second, func(c faketg.Call) bool {
		return c.Method == "editMessageReplyMarkup" && strings.Contains(fmt.Sprint(c.Params["reply_markup"]), next)
	}); !ok {
		t.Fatal("the panel button in the chat was not moved to the new link")
	}
}
