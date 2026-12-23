package daemon

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"omaremote/internal/auth"
	"omaremote/internal/config"
	"omaremote/internal/faketg"
)

func (e *env) do(method, path, token string, body any) (int, []byte) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(method, e.base+path, bytes.NewReader(b))
	if err != nil {
		e.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, out
}

func (e *env) login(age time.Duration) (int, string) {
	e.t.Helper()
	data := auth.SignInitData(testToken, map[string]string{
		"auth_date": fmt.Sprint(time.Now().Add(-age).Unix()), "user": fmt.Sprintf(`{"id":%d}`, admin),
	})
	code, raw := e.do("POST", "/api/auth", "", map[string]string{"init_data": data})
	var m struct{ Token string }
	_ = json.Unmarshal(raw, &m)
	return code, m.Token
}

// unlocked returns a token of a session that gave its second factor.
func (e *env) unlocked() string {
	s := e.app.sessions.Create(admin, "test", "127.0.0.1")
	e.app.sessions.Elevate(s.Token, time.Hour)
	return s.Token
}

func TestHardening(t *testing.T) {
	e := start(t)
	hash, err := auth.HashPIN("9876")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.app.store.UpdateSecrets(func(s *config.Secrets) error { s.PinHash = hash; return nil }); err != nil {
		t.Fatal(err)
	}

	t.Run("an expired page does not lock out a fresh login", func(t *testing.T) {
		for i := 0; i < 15; i++ {
			if code, _ := e.login(48 * time.Hour); code != http.StatusUnauthorized {
				t.Fatalf("expired login #%d = %d", i, code)
			}
		}
		if code, _ := e.login(0); code != http.StatusOK {
			t.Fatalf("fresh login = %d", code)
		}
	})

	t.Run("download links", func(t *testing.T) {
		tok := e.unlocked()
		dir := filepath.Join(e.home, "real")
		link := func(p string) string {
			code, raw := e.do("POST", "/api/files/link", tok, map[string]string{"path": p})
			var m struct{ URL string }
			if err := json.Unmarshal(raw, &m); err != nil || code != 200 {
				t.Fatalf("link = %d %s", code, raw)
			}
			return strings.TrimPrefix("http://"+e.addr+m.URL, e.base)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{filepath.Join(dir, "a.txt"), dir} {
			l := link(p)
			if code, _ := e.do("HEAD", l, "", nil); code != 200 {
				t.Fatalf("HEAD = %d", code)
			}
			if code, raw := e.do("GET", l, "", nil); code != 200 || len(raw) == 0 {
				t.Fatalf("GET after HEAD = %d", code)
			} else if p == dir {
				if _, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err != nil {
					t.Fatal(err)
				}
			}
			if code, _ := e.do("GET", l, "", nil); code != 404 {
				t.Fatalf("second GET = %d", code)
			}
		}
	})

	t.Run("revoking a session cuts its terminal at once", func(t *testing.T) {
		tok := e.unlocked()
		term, err := e.app.terms.Create(80, 24)
		if err != nil {
			t.Fatal(err)
		}
		defer e.app.terms.Kill(term.ID())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.base, "http")+"/api/ws/terminal/"+term.ID(),
			&websocket.DialOptions{Subprotocols: []string{"omaremote", tok}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
		e.app.sessions.Revoke(auth.SessionID(tok))
		for {
			if _, _, err := c.Read(ctx); err != nil {
				break
			}
		}
		if ctx.Err() != nil {
			t.Fatal("terminal stayed open after its session was revoked")
		}
	})

	t.Run("a stranger cannot flood the log", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			e.fake.Text(777, "spam")
		}
		time.Sleep(time.Second)
		n := 0
		for _, x := range e.app.auditLog.Recent(0) {
			if x.Action == "unauthorized" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%d log entries for one stranger, want 1", n)
		}
	})

	t.Run("a failed scheduled power action is reported", func(t *testing.T) {
		e.since = e.fake.LastSeq()
		e.app.scheduledPower("suspend", errors.New("not <allowed>"))
		e.sent(admin, "not &lt;allowed&gt;", 5*time.Second)
	})

	t.Run("/get of a folder leaves files in /tmp alone", func(t *testing.T) {
		if _, err := e.app.store.Update(func(c *config.Config) error { c.Security.ChatControls = true; return nil }); err != nil {
			t.Fatal(err)
		}
		e.app.SettingsChanged()
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		mine := filepath.Join(tmp, "docs.zip")
		if err := os.WriteFile(mine, []byte("precious"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(e.home, "docs")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.since = e.fake.LastSeq()
		e.fake.Text(admin, "/get "+dir)
		e.sent(admin, "locked", 5*time.Second)
		e.fake.Text(admin, "9876")
		if _, ok := e.fake.WaitFor(e.since, 10*time.Second, func(c faketg.Call) bool { return c.Method == "sendDocument" }); !ok {
			t.Fatal("the folder was not sent")
		}
		time.Sleep(300 * time.Millisecond)
		if b, err := os.ReadFile(mine); err != nil || string(b) != "precious" {
			t.Fatalf("the user's own /tmp file: %q, %v", b, err)
		}
		if left, _ := filepath.Glob(filepath.Join(tmp, "omaremote-*")); len(left) != 0 {
			t.Fatalf("left behind: %v", left)
		}
	})

	t.Run("parallel PIN guesses count one by one", func(t *testing.T) {
		_, tok := e.login(0)
		var mu sync.Mutex
		var wg sync.WaitGroup
		codes := map[int]int{}
		for i := 0; i < 40; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				code, _ := e.do("POST", "/api/elevate", tok, map[string]string{"pin": fmt.Sprintf("%04d", i)})
				mu.Lock()
				codes[code]++
				mu.Unlock()
			}()
		}
		wg.Wait()
		if codes[403] != 5 || codes[429] != 35 {
			t.Fatalf("codes = %v, want 5 checked and 35 refused", codes)
		}
	})
}
