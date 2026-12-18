package tg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestPlainText(t *testing.T) {
	if got := PlainText("<b>a &amp; b</b> <code>x&lt;y</code>"); got != "a & b x<y" {
		t.Fatalf("PlainText = %q", got)
	}
}

// A message whose HTML Telegram cannot parse is sent again as plain text.
func TestSendMessageFallsBackToPlainText(t *testing.T) {
	var mu sync.Mutex
	var calls []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		mu.Lock()
		calls = append(calls, p)
		mu.Unlock()
		if p["parse_mode"] == "HTML" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: Unsupported start tag"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"chat":{"id":1,"type":"private"}}}`))
	}))
	defer srv.Close()
	c := New("1:x", srv.URL)
	m, err := c.SendMessage(context.Background(), 1, "path <x> &amp; <b>y</b>", SendOpts{})
	if err != nil || m.MessageID != 7 {
		t.Fatalf("SendMessage = %v, %v", m, err)
	}
	if len(calls) != 2 || strings.Contains(calls[1]["text"].(string), "<b>") {
		t.Fatalf("calls = %v", calls)
	}
}
