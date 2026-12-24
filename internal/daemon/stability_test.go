package daemon

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"omaremote/internal/auth"
	"omaremote/internal/config"
	"omaremote/internal/faketg"
)

func (e *env) setPIN(pin string) {
	e.t.Helper()
	hash, err := auth.HashPIN(pin)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.app.store.UpdateSecrets(func(s *config.Secrets) error { s.PinHash = hash; return nil }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) dialTerminal(ctx context.Context, tok, id string) *websocket.Conn {
	e.t.Helper()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.base, "http")+"/api/ws/terminal/"+id,
		&websocket.DialOptions{Subprotocols: []string{"omaremote", tok}})
	if err != nil {
		e.t.Fatal(err)
	}
	c.SetReadLimit(-1)
	return c
}

func TestStabilityAPI(t *testing.T) {
	e := start(t)
	e.setPIN("9876")
	tok := e.unlocked()

	// Two devices on one terminal each get the exact output.
	t.Run("two viewers of one terminal", func(t *testing.T) {
		term, err := e.app.terms.Create(80, 24)
		if err != nil {
			t.Fatal(err)
		}
		defer e.app.terms.Kill(term.ID())
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var wg sync.WaitGroup
		outs := make([]bytes.Buffer, 3)
		for i := range outs {
			c := e.dialTerminal(ctx, tok, term.ID())
			defer c.CloseNow()
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					typ, data, err := c.Read(ctx)
					if err != nil {
						return
					}
					if typ == websocket.MessageBinary {
						outs[i].Write(data)
						if bytes.Contains(outs[i].Bytes(), []byte("END-42")) {
							return
						}
					}
				}
			}()
		}
		time.Sleep(300 * time.Millisecond)
		_ = term.Write([]byte("bash -c 'for i in $(seq 1 4000); do echo row-$i; done; echo END-$((41+1))'\n"))
		wg.Wait()
		if ctx.Err() != nil {
			t.Fatal("a viewer never got the end of the output")
		}
	})

	t.Run("a cut-off upload is not a success", func(t *testing.T) {
		dir := filepath.Join(e.home, "up")
		body := "--B\r\nContent-Disposition: form-data; name=\"file\"; filename=\"one.txt\"\r\n\r\none\r\n--B\r\nContent-Disposition: form-"
		// The connection ends before the announced length has arrived.
		c, err := net.Dial("tcp", e.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		path := strings.TrimPrefix(e.base, "http://"+e.addr)
		fmt.Fprintf(c, "POST %s/api/files/upload?dir=%s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n"+
			"Content-Type: multipart/form-data; boundary=B\r\nContent-Length: %d\r\n\r\n%s", path, dir, e.addr, tok, len(body)+500, body)
		_ = c.(*net.TCPConn).CloseWrite()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		res, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if raw, _ := io.ReadAll(res.Body); res.StatusCode == 200 {
			t.Fatalf("half an upload answered 200 %s", raw)
		}
	})

	t.Run("a negative delay never runs a power action", func(t *testing.T) {
		// Before panics, so nothing can reach the real power action.
		e.app.pwr.Before = func(string) { panic("a power action would have run") }
		code, raw := e.do("POST", "/api/power", tok, map[string]any{"action": "suspend", "delay_seconds": -5})
		if code != 400 {
			t.Fatalf("negative delay = %d %s, want 400", code, raw)
		}
	})

	t.Run("only files and folders can be downloaded", func(t *testing.T) {
		fifo := filepath.Join(e.home, "pipe")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"/dev/zero", fifo} {
			if code, raw := e.do("POST", "/api/files/link", tok, map[string]string{"path": p}); code == 200 {
				t.Errorf("link for %s = 200 %s", p, raw)
			}
		}
	})
}

// Overlapping switches (widget, CLI, tunnel restart) must leave nothing behind.
func TestOverlappingSwitches(t *testing.T) {
	e := start(t)
	for round := 0; round < 3; round++ {
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); _ = e.app.Enable("panel") }()
		}
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = e.app.HandleControl(context.Background(), "restart_tunnel", nil) }()
		wg.Wait()
		e.app.Disable("panel")
		if c, err := net.DialTimeout("tcp", e.addr, time.Second); err == nil {
			c.Close()
			t.Fatal("the web server still listens after switching off")
		}
	}
	time.Sleep(300 * time.Millisecond)
	mark := e.fake.LastSeq()
	e.fake.Text(admin, "/start")
	if c, ok := e.fake.WaitFor(mark, 2*time.Second, func(c faketg.Call) bool { return c.Method == "sendMessage" }); ok {
		t.Fatalf("a bot still answers after switching off: %v", c.Params["text"])
	}
}

// Switching off while switching on is still under way must end switched off.
func TestOffWinsOverAStartInProgress(t *testing.T) {
	e := start(t)
	for i := 0; i < 15; i++ {
		go func() { _ = e.app.Enable("panel") }()
		time.Sleep(time.Duration(i) * 200 * time.Microsecond)
		e.app.Disable("panel")
		time.Sleep(50 * time.Millisecond)
		e.app.mu.Lock()
		on, web := e.app.enabled, e.app.web != nil
		e.app.mu.Unlock()
		if on != web {
			t.Fatalf("round %d: enabled=%v but web server running=%v", i, on, web)
		}
	}
}

func TestShutdownWithDeadViewers(t *testing.T) {
	e := start(t)
	e.setPIN("9876")
	term, err := e.app.terms.Create(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for i := 0; i < 3; i++ {
		c := e.dialTerminal(ctx, e.unlocked(), term.ID()) // never reads: a phone that lost its network
		defer c.CloseNow()
	}
	e.app.mu.Lock()
	w := e.app.web
	e.app.mu.Unlock()
	t0 := time.Now()
	w.Close()
	if d := time.Since(t0); d > 5*time.Second {
		t.Fatalf("stopping took %s; systemd kills the service after 10s", d)
	}
}
