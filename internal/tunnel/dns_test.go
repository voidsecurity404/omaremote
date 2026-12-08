package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func swapLookup(t *testing.T, fn func(context.Context, string) ([]string, error)) {
	old := quickLookup
	quickLookup = fn
	t.Cleanup(func() { quickLookup = old })
}

func TestIsQuickHost(t *testing.T) {
	for host, want := range map[string]bool{
		"abc-def.trycloudflare.com":  true,
		"abc-def.trycloudflare.com.": true,
		"trycloudflare.com":          false,
		"eviltrycloudflare.com":      false,
		"example.com":                false,
	} {
		if got := isQuickHost(host); got != want {
			t.Errorf("isQuickHost(%q) = %v", host, got)
		}
	}
}

func TestWaitPublishedPollsUntilPublished(t *testing.T) {
	var calls atomic.Int32
	swapLookup(t, func(context.Context, string) ([]string, error) {
		if calls.Add(1) < 3 {
			return nil, errNotPublished
		}
		return []string{"104.16.230.132"}, nil
	})
	if err := waitPublished(context.Background(), "x.trycloudflare.com", 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("lookups = %d, want 3", calls.Load())
	}
}

func TestWaitPublishedGivesUpWhenDNSUnreachable(t *testing.T) {
	swapLookup(t, func(context.Context, string) ([]string, error) {
		return nil, errors.Join(errNoAuthDNS, errors.New("i/o timeout"))
	})
	start := time.Now()
	err := waitPublished(context.Background(), "x.trycloudflare.com", time.Minute)
	if !errors.Is(err, errNoAuthDNS) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("kept polling an unreachable DNS server")
	}
}

func TestWaitPublishedTimesOut(t *testing.T) {
	swapLookup(t, func(context.Context, string) ([]string, error) { return nil, errNotPublished })
	if err := waitPublished(context.Background(), "x.trycloudflare.com", 1500*time.Millisecond); !errors.Is(err, errNotPublished) {
		t.Fatalf("err = %v", err)
	}
}

func TestPreferIPv4(t *testing.T) {
	got := preferIPv4([]string{"2606:4700::1", "104.16.230.132", "2606:4700::2", "104.16.231.132"})
	if strings.Join(got, ",") != "104.16.230.132,104.16.231.132,2606:4700::1,2606:4700::2" {
		t.Fatalf("got %v", got)
	}
}

// A quick-tunnel name is dialled at the authoritative address, never through
// the system resolver; an unpublished one is not dialled at all.
func TestDialQuickUsesAuthoritativeAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	var asked atomic.Value
	swapLookup(t, func(_ context.Context, host string) ([]string, error) {
		asked.Store(host)
		if strings.HasPrefix(host, "missing") {
			return nil, errNotPublished
		}
		return []string{"::1x", "127.0.0.1"}, nil // first one is unusable
	})
	c, err := dialQuick(context.Background(), "tcp", net.JoinHostPort("abc.trycloudflare.com", port))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if asked.Load() != "abc.trycloudflare.com" {
		t.Fatalf("asked %v", asked.Load())
	}
	if _, err := dialQuick(context.Background(), "tcp", net.JoinHostPort("missing.trycloudflare.com", port)); !errors.Is(err, errNotPublished) {
		t.Fatalf("unpublished name: err = %v", err)
	}
	// Other names dial normally without asking.
	asked.Store("")
	c, err = dialQuick(context.Background(), "tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if asked.Load() != "" {
		t.Fatal("looked up a non-quick host")
	}
}
