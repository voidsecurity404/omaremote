package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"omaremote/internal/auth"
	"omaremote/internal/desktop"
	"omaremote/internal/screen"
	"omaremote/internal/terminal"
)

// wsSession reads the session token from the WebSocket subprotocol list
// (["omaremote", "<token>"]) — browsers cannot set headers on WebSockets,
// and a query parameter would end up in proxy logs — and checks access.
func (s *Server) wsSession(w http.ResponseWriter, r *http.Request, needElevation bool) (auth.Session, bool) {
	var token string
	for _, p := range strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",") {
		p = strings.TrimSpace(p)
		if p != "" && p != "omaremote" {
			token = p
		}
	}
	sess, ok := s.host.Sessions().Get(token)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", s.t("err.session_expired"))
		return sess, false
	}
	if !s.gate(w, sess) {
		return sess, false
	}
	if needElevation && !s.elevated(sess) {
		writeErr(w, http.StatusForbidden, "elevation_required", s.t("err.confirm"))
		return sess, false
	}
	return sess, true
}

// wsAccept upgrades the connection and tracks it so Close can end it.
func (s *Server) wsAccept(w http.ResponseWriter, r *http.Request) (*websocket.Conn, bool) {
	// The tunnel rewrites Host to the local listen address, while the phone's
	// Origin is the public tunnel host: without naming that host here the
	// library's same-origin check refuses every browser WebSocket (403) and
	// the terminal and live screen never connect.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:   []string{"omaremote"},
		OriginPatterns: s.publicHosts(),
	})
	if err != nil {
		s.log.Warn("websocket refused", "path", strings.TrimPrefix(r.URL.Path, s.prefix), "origin", r.Header.Get("Origin"), "err", err)
		return nil, false
	}
	untrack, ok := s.track(c)
	if !ok {
		c.Close(websocket.StatusGoingAway, "server stopped")
		return nil, false
	}
	go func() {
		<-r.Context().Done()
		untrack()
	}()
	return c, true
}

// wsAuth checks access, then upgrades.
func (s *Server) wsAuth(w http.ResponseWriter, r *http.Request, needElevation bool) (*websocket.Conn, auth.Session, bool) {
	sess, ok := s.wsSession(w, r, needElevation)
	if !ok {
		return nil, sess, false
	}
	c, ok := s.wsAccept(w, r)
	return c, sess, ok
}

func (s *Server) terminalForWS(w http.ResponseWriter, r *http.Request) (*terminal.Session, auth.Session, bool) {
	sess, ok := s.wsSession(w, r, true)
	if !ok {
		return nil, sess, false
	}
	term := s.host.Terminals().Get(r.PathValue("id"))
	if term == nil {
		writeErr(w, http.StatusNotFound, "not_found", s.t("err.terminal_not_found"))
		return nil, sess, false
	}
	return term, sess, true
}

type wsMsg struct {
	T       string  `json:"t"`
	On      bool    `json:"on,omitempty"`
	Cols    int     `json:"cols,omitempty"`
	Rows    int     `json:"rows,omitempty"`
	Code    int     `json:"code,omitempty"`
	FPS     float64 `json:"fps,omitempty"`
	Quality int     `json:"quality,omitempty"`
	Scale   float64 `json:"scale,omitempty"`
	Output  string  `json:"output,omitempty"`
	Error   string  `json:"error,omitempty"`
}

func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	// Authenticate before saying whether the terminal exists.
	term, sess, ok := s.terminalForWS(w, r)
	if !ok {
		return
	}
	c, ok := s.wsAccept(w, r)
	if !ok {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	snapshot, out, detach := term.Attach()
	defer detach()
	s.host.Changed()
	defer s.host.Changed()

	if len(snapshot) > 0 {
		wctx, wcancel := context.WithTimeout(ctx, 20*time.Second)
		err := c.Write(wctx, websocket.MessageBinary, snapshot)
		wcancel()
		if err != nil {
			return
		}
	}
	_ = writeWSJSON(ctx, c, wsMsg{T: "ready"})

	// A viewer counts as looking until its page says otherwise.
	watching := true
	term.Watch(1)
	defer func() {
		if watching {
			term.Watch(-1)
		}
	}()

	// Output pump.
	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-out:
				if !ok {
					select {
					case <-term.Done():
						_ = writeWSJSON(ctx, c, wsMsg{T: "exit", Code: term.ExitCode()})
						c.Close(websocket.StatusNormalClosure, "shell exited")
					default:
						// Dropped for being too slow: tell the client to reattach.
						c.Close(websocket.StatusTryAgainLater, "reattach")
					}
					return
				}
				// Coalesce bursts into one frame.
				// The chunk is shared with the other viewers: cap it, so append
				// copies instead of writing into their memory.
				buf := chunk[:len(chunk):len(chunk)]
			drain:
				for len(buf) < 256<<10 {
					select {
					case more, ok := <-out:
						if !ok {
							break drain
						}
						buf = append(buf, more...)
					default:
						break drain
					}
				}
				wctx, wcancel := context.WithTimeout(ctx, 20*time.Second)
				err := c.Write(wctx, websocket.MessageBinary, buf)
				wcancel()
				if err != nil {
					return
				}
			}
		}
	}()

	// Keep the session alive while the terminal is open.
	go func() {
		t := time.NewTicker(60 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-sess.Done():
				cancel() // revoked: stop taking input at once
				return
			case <-t.C:
				if _, ok := s.host.Sessions().Get(sess.Token); !ok {
					c.Close(websocket.StatusPolicyViolation, s.t("err.session_expired"))
					cancel()
					return
				}
			}
		}
	}()

	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		switch typ {
		case websocket.MessageBinary:
			if err := term.Write(data); err != nil {
				return
			}
		case websocket.MessageText:
			var m wsMsg
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.T {
			case "resize":
				_ = term.Resize(m.Cols, m.Rows)
			case "watch":
				if m.On != watching {
					watching = m.On
					if watching {
						term.Watch(1)
					} else {
						term.Watch(-1)
					}
				}
			case "ping":
				_ = writeWSJSON(ctx, c, wsMsg{T: "pong"})
			}
		}
	}
}

func writeWSJSON(ctx context.Context, c *websocket.Conn, m wsMsg) error {
	b, _ := json.Marshal(m)
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.Write(wctx, websocket.MessageText, b)
}

// handleScreenWS streams JPEG frames. The client acknowledges each frame, so
// a slow phone connection lowers the frame rate instead of building a backlog.
func (s *Server) handleScreenWS(w http.ResponseWriter, r *http.Request) {
	c, sess, ok := s.wsAuth(w, r, false)
	if !ok {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 10)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	q := r.URL.Query()
	opts := wsMsg{FPS: 2, Quality: 55, Scale: 0.6, Output: q.Get("output")}
	if v, err := strconv.ParseFloat(q.Get("fps"), 64); err == nil {
		opts.FPS = v
	}
	if v, err := strconv.Atoi(q.Get("quality")); err == nil {
		opts.Quality = v
	}
	if v, err := strconv.ParseFloat(q.Get("scale"), 64); err == nil {
		opts.Scale = v
	}
	clampOpts(&opts)

	s.host.LiveScreen(1)
	defer s.host.LiveScreen(-1)
	s.audit("screen.live", opts.Output, nil)
	if s.host.Config().Privacy.NotifyLocalSessions {
		desktop.Notify("Omaremote", s.t("local.session"), false)
	}

	go func() {
		select {
		case <-ctx.Done():
		case <-sess.Done():
			cancel()
		}
	}()

	acks := make(chan struct{}, 4)
	optsCh := make(chan wsMsg, 4)
	go func() {
		defer cancel()
		for {
			typ, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var m wsMsg
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.T {
			case "ack":
				select {
				case acks <- struct{}{}:
				default:
				}
			case "opts":
				select {
				case optsCh <- m:
				default:
				}
			}
		}
	}()

	lastCheck := time.Now()
	for ctx.Err() == nil {
		start := time.Now()
		select {
		case m := <-optsCh:
			opts.FPS, opts.Quality, opts.Scale, opts.Output = m.FPS, m.Quality, m.Scale, m.Output
			clampOpts(&opts)
		default:
		}
		if time.Since(lastCheck) > 30*time.Second {
			if _, ok := s.host.Sessions().Get(sess.Token); !ok {
				c.Close(websocket.StatusPolicyViolation, s.t("err.session_expired"))
				return
			}
			lastCheck = time.Now()
		}
		cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
		frame, err := screen.Capture(cctx, screen.Target{Output: opts.Output}, screen.Options{JPEG: true, Quality: opts.Quality, Scale: opts.Scale})
		ccancel()
		if err != nil {
			_ = writeWSJSON(ctx, c, wsMsg{T: "error", Error: err.Error()})
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}
		wctx, wcancel := context.WithTimeout(ctx, 15*time.Second)
		err = c.Write(wctx, websocket.MessageBinary, frame)
		wcancel()
		if err != nil {
			return
		}
		select {
		case <-acks:
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
		wait := time.Duration(float64(time.Second)/opts.FPS) - time.Since(start)
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}
}

func clampOpts(o *wsMsg) {
	if o.FPS <= 0 || o.FPS > 15 {
		o.FPS = 2
	}
	if o.Quality < 10 || o.Quality > 95 {
		o.Quality = 55
	}
	if o.Scale <= 0.1 || o.Scale > 1 {
		o.Scale = 0.6
	}
}
