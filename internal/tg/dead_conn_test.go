package tg

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A captive portal's or proxy's 404 page is not Telegram refusing the token.
func TestForeign404IsNotARejectedToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	_, err := New("1:x", srv.URL).GetMe(context.Background())
	if err == nil || IsUnauthorized(err) {
		t.Fatalf("err = %v, unauthorized = %v", err, IsUnauthorized(err))
	}
}

// After a suspend or a Wi-Fi change the old connection swallows everything
// silently. The next requests must move to a new one.
func TestDeadConnectionIsReplaced(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":1}}`)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	// A relay whose existing connections can be turned into black holes.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var mu sync.Mutex
	var holes []*atomic.Bool
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				return
			}
			dead := &atomic.Bool{}
			mu.Lock()
			holes = append(holes, dead)
			mu.Unlock()
			relay := func(dst, src net.Conn) {
				b := make([]byte, 32<<10)
				for {
					n, err := src.Read(b)
					if err != nil {
						return
					}
					if !dead.Load() {
						_, _ = dst.Write(b[:n])
					}
				}
			}
			go relay(up, c)
			go relay(c, up)
		}
	}()

	c := New("1:x", "https://"+ln.Addr().String())
	tr := c.hc.Transport.(*http.Transport)
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.TLSClientConfig.NextProtos = nil
	if _, err := c.GetMe(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	for _, h := range holes {
		h.Store(true)
	}
	mu.Unlock()
	deadline := time.Now().Add(40 * time.Second)
	for n := 1; ; n++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := c.GetMe(ctx)
		cancel()
		if err == nil {
			t.Logf("recovered at try %d", n)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still on the dead connection after %d tries: %v", n, err)
		}
		if !strings.Contains(err.Error(), "deadline") {
			t.Logf("try %d: %v", n, err)
		}
	}
}
