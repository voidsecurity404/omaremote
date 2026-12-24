// Package faketg is an in-memory stand-in for the Telegram Bot API, used by
// tests and the end-to-end harness. It records every call, serves queued
// updates to getUpdates (long polling included) and answers everything else
// with plausible results. It never talks to the network.
package faketg

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Call is one recorded Bot API request.
type Call struct {
	Seq      int            `json:"seq"`
	Method   string         `json:"method"`
	Params   map[string]any `json:"params"`
	FileName string         `json:"file_name,omitempty"`
	FileSize int64          `json:"file_size,omitempty"`
	Failed   bool           `json:"failed,omitempty"`
	Time     time.Time      `json:"time"`
}

// Server implements the Bot API for one token.
type Server struct {
	Token   string
	BotID   int64
	BotUser string

	mu       sync.Mutex
	calls    []Call
	updates  []map[string]any
	nextUpd  int64
	nextMsg  int
	notify   chan struct{}
	unauthed bool
	failNext map[string]int
}

// New returns a fake for token.
func New(token string) *Server {
	return &Server{Token: token, BotID: 999000111, BotUser: "omaremote_test_bot", nextUpd: 1, nextMsg: 100, notify: make(chan struct{})}
}

// FailNext makes the next n calls of method fail with a server error (the
// call is still recorded, with Failed set).
func (s *Server) FailNext(method string, n int) {
	s.mu.Lock()
	if s.failNext == nil {
		s.failNext = map[string]int{}
	}
	s.failNext[method] = n
	s.mu.Unlock()
}

// SetUnauthorized makes every call fail with 401 (a revoked token).
func (s *Server) SetUnauthorized(v bool) {
	s.mu.Lock()
	s.unauthed = v
	s.mu.Unlock()
}

func (s *Server) wake() {
	close(s.notify)
	s.notify = make(chan struct{})
}

// Push queues an update (update_id is assigned).
func (s *Server) Push(u map[string]any) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextUpd
	s.nextUpd++
	u["update_id"] = id
	s.updates = append(s.updates, u)
	s.wake()
	return id
}

// Text is a convenience for a private text message from user.
func (s *Server) Text(userID int64, text string) int64 {
	return s.Push(map[string]any{"message": map[string]any{
		"message_id": time.Now().UnixNano() % 1e6,
		"date":       time.Now().Unix(),
		"from":       map[string]any{"id": userID, "is_bot": false, "first_name": "User", "username": "user"},
		"chat":       map[string]any{"id": userID, "type": "private"},
		"text":       text,
	}})
}

// Callback is a convenience for an inline-button press from user.
func (s *Server) Callback(userID int64, data string) int64 {
	return s.Push(map[string]any{"callback_query": map[string]any{
		"id":   "cb" + time.Now().Format("150405.000000"),
		"from": map[string]any{"id": userID, "is_bot": false, "first_name": "User"},
		"message": map[string]any{
			"message_id": 1, "date": time.Now().Unix(),
			"chat": map[string]any{"id": userID, "type": "private"},
		},
		"data": data,
	}})
}

// Calls returns a copy of recorded calls with Seq > since.
func (s *Server) Calls(since int) []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Call
	for _, c := range s.calls {
		if c.Seq > since {
			out = append(out, c)
		}
	}
	return out
}

// LastSeq is the sequence number of the newest call.
func (s *Server) LastSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// WaitFor waits until a call after since matches; ok is false on timeout.
func (s *Server) WaitFor(since int, timeout time.Duration, match func(Call) bool) (Call, bool) {
	deadline := time.Now().Add(timeout)
	for {
		for _, c := range s.Calls(since) {
			if match(c) {
				return c, true
			}
		}
		if time.Now().After(deadline) {
			return Call{}, false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *Server) record(c Call) Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.Seq = len(s.calls) + 1
	c.Time = time.Now()
	s.calls = append(s.calls, c)
	return c
}

// ServeHTTP handles /bot<token>/<method> plus /_test/* control endpoints.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/_test/") {
		s.control(w, r)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
	if !ok {
		http.NotFound(w, r)
		return
	}
	token, method, ok := strings.Cut(rest, "/")
	s.mu.Lock()
	unauthed := s.unauthed
	s.mu.Unlock()
	if !ok || token != s.Token || unauthed {
		writeErr(w, 401, "Unauthorized")
		return
	}
	call := Call{Method: method, Params: map[string]any{}}
	ct := r.Header.Get("Content-Type")
	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		mr, err := r.MultipartReader()
		if err != nil {
			writeErr(w, 400, "bad multipart")
			return
		}
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			if p.FileName() != "" {
				call.FileName = p.FileName()
				call.FileSize, _ = io.Copy(io.Discard, p)
				call.Params[p.FormName()] = "<file>"
			} else {
				b, _ := io.ReadAll(io.LimitReader(p, 1<<20))
				call.Params[p.FormName()] = string(b)
			}
			_ = p.Close()
		}
	default:
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if len(body) > 0 {
			_ = json.Unmarshal(body, &call.Params)
		}
	}
	if method == "getUpdates" {
		s.getUpdates(w, r, call.Params)
		return
	}
	s.mu.Lock()
	fail := s.failNext[method] > 0
	if fail {
		s.failNext[method]--
	}
	s.mu.Unlock()
	if fail {
		call.Failed = true
		s.record(call)
		writeErr(w, 500, "Internal Server Error")
		return
	}
	s.record(call)
	writeOK(w, s.result(method, call))
}

func (s *Server) result(method string, c Call) any {
	switch method {
	case "getMe":
		return map[string]any{"id": s.BotID, "is_bot": true, "first_name": "Omaremote Test", "username": s.BotUser}
	case "sendMessage", "editMessageText", "sendPhoto", "sendDocument", "sendVideo", "editMessageReplyMarkup":
		s.mu.Lock()
		s.nextMsg++
		id := s.nextMsg
		s.mu.Unlock()
		chat := int64(num(c.Params["chat_id"]))
		return map[string]any{"message_id": id, "date": time.Now().Unix(), "chat": map[string]any{"id": chat, "type": "private"}, "text": c.Params["text"]}
	case "getFile":
		return map[string]any{"file_id": c.Params["file_id"], "file_size": 5, "file_path": "documents/test.txt"}
	default:
		return true
	}
}

func (s *Server) getUpdates(w http.ResponseWriter, r *http.Request, p map[string]any) {
	offset := int64(num(p["offset"]))
	timeout := time.Duration(num(p["timeout"])) * time.Second
	if timeout > 2*time.Second {
		timeout = 2 * time.Second // keep tests quick; clients loop anyway
	}
	deadline := time.After(timeout)
	for {
		s.mu.Lock()
		var out []map[string]any
		keep := s.updates[:0]
		for _, u := range s.updates {
			id := int64(num(u["update_id"]))
			if id >= offset {
				out = append(out, u)
				keep = append(keep, u)
			}
		}
		s.updates = keep
		ch := s.notify
		s.mu.Unlock()
		if len(out) > 0 || timeout == 0 {
			if out == nil {
				out = []map[string]any{}
			}
			writeOK(w, out)
			return
		}
		select {
		case <-ch:
		case <-deadline:
			writeOK(w, []map[string]any{})
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/_test/calls":
		var since int
		_ = json.Unmarshal([]byte(r.URL.Query().Get("since")), &since)
		calls := s.Calls(since)
		if calls == nil {
			calls = []Call{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(calls)
	case "/_test/text":
		var req struct {
			User int64  `json:"user"`
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]int64{"update_id": s.Text(req.User, req.Text)})
	case "/_test/callback":
		var req struct {
			User int64  `json:"user"`
			Data string `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]int64{"update_id": s.Callback(req.User, req.Data)})
	default:
		http.NotFound(w, r)
	}
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		var f float64
		_ = json.Unmarshal([]byte(x), &f)
		return f
	}
	return 0
}

func writeOK(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func writeErr(w http.ResponseWriter, code int, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "description": desc})
}
