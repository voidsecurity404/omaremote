package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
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
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSecrets(func(s *config.Secrets) error { s.BotToken = testToken; return nil }); err != nil {
		t.Fatal(err)
	}

	app, err := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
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

func TestBotEndToEnd(t *testing.T) {
	e := start(t)

	t.Run("admin gets answers", func(t *testing.T) {
		e.fake.Text(admin, "/start")
		e.sent(admin, "Omaremote", 5*time.Second)
		e.fake.Text(admin, "/status")
		e.sent(admin, "CPU", 8*time.Second)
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
		for _, c := range e.fake.Calls(mark) {
			if chatID(c) == -100123 {
				t.Fatal("bot answered in a group")
			}
		}
	})

	t.Run("shell without PIN", func(t *testing.T) {
		e.since = e.fake.LastSeq()
		e.fake.Text(admin, "/sh echo omr-$((40+2))")
		e.sent(admin, "omr-42", 10*time.Second)
	})

	t.Run("shell with PIN", func(t *testing.T) {
		hash, err := auth.HashPIN("2580")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.app.Store().UpdateSecrets(func(s *config.Secrets) error { s.PinHash = hash; return nil }); err != nil {
			t.Fatal(err)
		}
		e.since = e.fake.LastSeq()
		e.fake.Text(admin, "/sh echo guarded-ok")
		e.sent(admin, "PIN", 5*time.Second)
		e.fake.Text(admin, "1111")
		e.sent(admin, "Wrong PIN", 5*time.Second)
		if _, ok := e.fake.WaitFor(0, time.Second, func(c faketg.Call) bool { return c.Method == "deleteMessage" }); !ok {
			t.Fatal("PIN message was not deleted")
		}
		e.fake.Text(admin, "2580")
		e.sent(admin, "guarded-ok", 10*time.Second)
	})

	t.Run("webapp", func(t *testing.T) { testWeb(t, e) })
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
	if tok == "" || me["second_factor"] != true || me["elevated"] != false {
		t.Fatalf("me = %v", me)
	}

	if code, _, raw := do("GET", "/api/system", tok, nil); code != 200 || !bytes.Contains(raw, []byte(`"cpu"`)) {
		t.Fatalf("system = %d", code)
	}
	// Dangerous endpoints need the second factor.
	code, m, _ := do("GET", "/api/files?path="+e.home, tok, nil)
	if code != http.StatusForbidden || m["error"] != "elevation_required" {
		t.Fatalf("files before elevation = %d %v", code, m)
	}
	if code, _, _ := do("POST", "/api/exec", tok, map[string]string{"command": "id"}); code != http.StatusForbidden {
		t.Fatalf("exec before elevation = %d", code)
	}
	if code, _, _ := do("POST", "/api/elevate", tok, map[string]string{"pin": "0000"}); code < 400 {
		t.Fatalf("wrong PIN elevated (%d)", code)
	}
	code, m, raw = do("POST", "/api/elevate", tok, map[string]string{"pin": "2580"})
	if code != 200 || m["elevated"] != true {
		t.Fatalf("elevate = %d %s", code, raw)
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

	// Revoking sessions logs the panel out.
	if code, _, _ := do("DELETE", "/api/sessions/all", tok, nil); code != 200 {
		t.Fatalf("revoke all = %d", code)
	}
	if code, _, _ := do("GET", "/api/system", tok, nil); code != http.StatusUnauthorized {
		t.Fatalf("revoked token still works (%d)", code)
	}
}
