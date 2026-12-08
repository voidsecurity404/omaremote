// Package control is the daemon's local API: a Unix socket speaking
// newline-delimited JSON, used by the CLI and the bar widget.
//
// The socket lives in the user's 0700 runtime directory and is itself 0600,
// so only the same user can reach it.
package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"omaremote/internal/core"
	"omaremote/internal/paths"
)

// Request is one command.
type Request struct {
	Cmd  string          `json:"cmd"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Response answers a Request.
type Response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Event is pushed to watchers.
type Event struct {
	Event string      `json:"event"`
	Data  core.Status `json:"data"`
}

// Handler executes commands.
type Handler interface {
	HandleControl(ctx context.Context, cmd string, args json.RawMessage) (any, error)
	Status() core.Status
	SubscribeStatus() (<-chan core.Status, func())
}

// Server listens on the control socket.
type Server struct {
	ln net.Listener
	h  Handler
}

// Listen creates the socket, replacing a stale one.
func Listen(path string, h Handler) (*Server, error) {
	if err := paths.EnsureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
		c.Close()
		return nil, errors.New("another omaremote daemon is already running")
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	s := &Server{ln: ln, h: h}
	go s.serve()
	return s, nil
}

// Close stops listening and removes the socket.
func (s *Server) Close() {
	path := s.ln.Addr().String()
	s.ln.Close()
	_ = os.Remove(path)
}

func (s *Server) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.conn(c)
	}
}

func (s *Server) conn(c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := bufio.NewReader(io.LimitReader(c, 4<<20))
	enc := json.NewEncoder(c)
	for {
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Minute))
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(Response{Error: "invalid request"})
			continue
		}
		if req.Cmd == "watch" {
			s.watch(ctx, c, enc)
			return
		}
		data, err := s.h.HandleControl(ctx, req.Cmd, req.Args)
		resp := Response{OK: err == nil}
		if err != nil {
			resp.Error = err.Error()
		} else if data != nil {
			resp.Data, _ = json.Marshal(data)
		}
		_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

func (s *Server) watch(ctx context.Context, c net.Conn, enc *json.Encoder) {
	ch, unsub := s.h.SubscribeStatus()
	defer unsub()
	// Detect the client going away (reads return EOF).
	go func() {
		_ = c.SetReadDeadline(time.Time{})
		buf := make([]byte, 64)
		for {
			if _, err := c.Read(buf); err != nil {
				c.Close()
				return
			}
		}
	}()
	send := func(st core.Status) bool {
		_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return enc.Encode(Event{Event: "status", Data: st}) == nil
	}
	if !send(s.h.Status()) {
		return
	}
	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case st := <-ch:
			if !send(st) {
				return
			}
		case <-keepalive.C:
			if !send(s.h.Status()) {
				return
			}
		}
	}
}

// Client talks to a running daemon.
type Client struct {
	conn net.Conn
	r    *bufio.Reader
}

// ErrNotRunning means no daemon answers on the socket.
var ErrNotRunning = errors.New("omaremote daemon is not running (start it with: systemctl --user start omaremote)")

// Dial connects to the daemon.
func Dial() (*Client, error) {
	c, err := net.DialTimeout("unix", paths.ControlSocket(), 2*time.Second)
	if err != nil {
		return nil, ErrNotRunning
	}
	return &Client{conn: c, r: bufio.NewReader(c)}, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Call sends a command and decodes the reply into out (may be nil).
func (c *Client) Call(cmd string, args any, out any, timeout time.Duration) error {
	req := Request{Cmd: cmd}
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		req.Args = b
	}
	b, _ := json.Marshal(req)
	_ = c.conn.SetDeadline(time.Now().Add(timeout))
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		return err
	}
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("daemon closed the connection: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Data) > 0 {
		return json.Unmarshal(resp.Data, out)
	}
	return nil
}

// Watch streams raw status lines to fn until the connection ends.
func (c *Client) Watch(fn func(line []byte) error) error {
	b, _ := json.Marshal(Request{Cmd: "watch"})
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		return err
	}
	_ = c.conn.SetDeadline(time.Time{})
	for {
		_ = c.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		line, err := c.r.ReadBytes('\n')
		if err != nil {
			return err
		}
		if err := fn(line); err != nil {
			return err
		}
	}
}
