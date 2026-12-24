// Package web serves the Telegram WebApp and its JSON/WebSocket API.
//
// Every route lives under a random path prefix (secrets.path_secret), so the
// tunnel's public URL alone reveals nothing; then every API call needs a
// session token obtained by presenting Telegram-signed initData.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"omaremote/internal/audit"
	"omaremote/internal/auth"
	"omaremote/internal/core"
	"omaremote/internal/i18n"
)

//go:embed all:dist
var distFS embed.FS

// Server is the WebApp HTTP server.
type Server struct {
	host     core.Host
	log      *slog.Logger
	srv      *http.Server
	ln       net.Listener
	prefix   string
	static   http.Handler
	authLim  *auth.Limiter
	links    *linkStore
	mu       sync.Mutex
	shutdown bool
	sockets  map[*websocket.Conn]struct{}
}

// New creates a server bound to the path secret.
func New(host core.Host, pathSecret string, log *slog.Logger) *Server {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	s := &Server{
		host:    host,
		log:     log,
		prefix:  "/" + pathSecret,
		static:  http.FileServer(http.FS(sub)),
		authLim: auth.NewLimiter(10, 10*time.Minute, 15*time.Minute),
		links:   newLinkStore(),
		sockets: map[*websocket.Conn]struct{}{},
	}
	return s
}

// Listen binds addr ("127.0.0.1:0" picks a free port) and serves in the background.
func (s *Server) Listen(addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	s.ln = ln
	s.srv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	go func() {
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("web server stopped", "err", err)
		}
	}()
	return ln.Addr().String(), nil
}

// Close stops the server and drops open WebSockets.
func (s *Server) Close() {
	s.mu.Lock()
	s.shutdown = true
	socks := s.sockets
	s.sockets = map[*websocket.Conn]struct{}{}
	s.mu.Unlock()
	// Say goodbye to all at once, and not for long: a phone that lost its
	// network never answers, and systemd kills a service that stops slowly.
	var wg sync.WaitGroup
	for c := range socks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Close(websocket.StatusGoingAway, "server stopped")
		}()
	}
	closed := make(chan struct{})
	go func() { wg.Wait(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		for c := range socks {
			go c.CloseNow()
		}
	}
	if s.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
	_ = s.srv.Close()
}

// HealthPath is probed by the tunnel manager.
func (s *Server) HealthPath() string { return s.prefix + "/healthz" }

// Prefix is the secret path prefix ("/abcd…").
func (s *Server) Prefix() string { return s.prefix }

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	p := s.prefix
	mux.HandleFunc("GET "+p+"/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("GET "+p, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, p+"/", http.StatusMovedPermanently)
	})
	mux.Handle("GET "+p+"/", http.StripPrefix(p, s.staticHandler()))
	mux.HandleFunc("POST "+p+"/api/auth", s.handleAuth)
	mux.HandleFunc("GET "+p+"/api/dl/{token}", s.handleDownloadLink)

	// Three levels: "locked" routes work before the PIN / Face ID is given
	// (to give it, or to create the first PIN); "api" routes need the
	// session unlocked; "elevated" routes need a recent confirmation.
	locked := func(pattern string, h http.HandlerFunc) {
		mux.Handle(withPrefix(pattern, p), s.authed(h, accessLocked))
	}
	api := func(pattern string, h http.HandlerFunc) {
		mux.Handle(withPrefix(pattern, p), s.authed(h, accessUnlocked))
	}
	elevated := func(pattern string, h http.HandlerFunc) {
		mux.Handle(withPrefix(pattern, p), s.authed(h, accessElevated))
	}

	locked("GET /api/me", s.handleMe)
	locked("POST /api/elevate", s.handleElevate)
	locked("POST /api/biometric/register", s.handleBiometricRegister)
	elevated("DELETE /api/biometric", s.handleBiometricDelete)
	locked("POST /api/pin", s.handlePinSet)
	elevated("DELETE /api/pin", s.handlePinDelete)
	locked("POST /api/logout", s.handleLogout)

	api("GET /api/status", s.handleStatus)
	api("GET /api/system", s.handleSystem)
	api("GET /api/processes", s.handleProcesses)
	elevated("POST /api/processes/{pid}/kill", s.handleKill)
	api("GET /api/monitors", s.handleMonitors)
	api("GET /api/screenshot", s.handleScreenshot)
	api("POST /api/screenshot/telegram", s.handleScreenshotTelegram)
	api("POST /api/power", s.handlePower)
	api("DELETE /api/power", s.handlePowerCancel)
	elevated("POST /api/exec", s.handleExec)
	api("GET /api/terminals", s.handleTerminals)
	api("GET /api/claude", s.handleClaude)
	elevated("GET /api/claude/answer", s.handleClaudeAnswer)
	elevated("POST /api/claude/restart", s.handleClaudeRestart)
	api("GET /api/claude/dirs", s.handleClaudeDirs)
	elevated("POST /api/claude/dir", s.handleClaudeDir)
	api("GET /api/claude/prompts", s.handlePrompts)
	elevated("PUT /api/claude/prompts", s.handlePromptsSave)
	api("GET /api/claude/changes", s.handleChanges)
	elevated("GET /api/claude/changes/{id}", s.handleChange)
	elevated("POST /api/claude/changes/{id}/{what}", s.handleChangeUndo)
	elevated("POST /api/claude/changes/accept", s.handleChangesAccept)

	api("GET /api/tasks", s.handleTasks)
	elevated("POST /api/tasks", s.handleTaskStart)
	elevated("GET /api/tasks/{id}", s.handleTask)
	elevated("POST /api/tasks/{id}/stop", s.handleTaskStop)
	elevated("DELETE /api/tasks", s.handleTasksClear)
	elevated("POST /api/processes/{pid}/watch", s.handleProcessWatch)
	elevated("PUT /api/plans", s.handlePlanSave)
	elevated("POST /api/plans/{id}/run", s.handlePlanRun)
	elevated("DELETE /api/plans/{id}", s.handlePlanDelete)

	api("GET /api/history", s.handleHistory)
	api("GET /api/health", s.handleHealth)
	api("GET /api/update", s.handleUpdate)
	elevated("POST /api/update", s.handleUpdateStart)
	elevated("GET /api/files/search", s.handleFileSearch)

	elevated("POST /api/terminals", s.handleTerminalCreate)
	elevated("DELETE /api/terminals/{id}", s.handleTerminalDelete)
	mux.HandleFunc("GET "+p+"/api/ws/terminal/{id}", s.handleTerminalWS)
	mux.HandleFunc("GET "+p+"/api/ws/screen", s.handleScreenWS)

	elevated("GET /api/files", s.handleFiles)
	elevated("GET /api/files/view", s.handleFileView)
	elevated("POST /api/files/link", s.handleFileLink)
	elevated("POST /api/files/upload", s.handleUpload)
	elevated("POST /api/files/mkdir", s.handleMkdir)
	elevated("POST /api/files/rename", s.handleRename)
	elevated("POST /api/files/delete", s.handleDelete)
	elevated("POST /api/files/telegram", s.handleFileTelegram)

	elevated("GET /api/clipboard", s.handleClipboardGet)
	api("POST /api/clipboard", s.handleClipboardSet)
	api("GET /api/media", s.handleMedia)
	api("POST /api/media", s.handleMediaAction)
	api("GET /api/windows", s.handleWindows)
	api("POST /api/windows", s.handleWindowAction)
	elevated("POST /api/launch", s.handleLaunch)
	api("POST /api/notify", s.handleNotify)
	api("POST /api/open", s.handleOpen)
	api("GET /api/omarchy", s.handleOmarchy)
	api("POST /api/omarchy", s.handleOmarchyAction)
	api("GET /api/macros", s.handleMacros)
	elevated("PUT /api/macros", s.handleMacrosSave)
	elevated("POST /api/macros/{id}/run", s.handleMacroRun)
	api("GET /api/audit", s.handleAudit)
	api("GET /api/settings", s.handleSettings)
	api("PUT /api/settings", s.handleSettingsSave)
	api("GET /api/sessions", s.handleSessions)
	api("DELETE /api/sessions/{id}", s.handleSessionRevoke)
	elevated("POST /api/camera", s.handleCamera)
	api("POST /api/record", s.handleRecord)
	api("GET /api/input", s.handleInputCaps)
	elevated("POST /api/input", s.handleInput)
	api("POST /api/panic", s.handlePanic)

	return s.secure(mux)
}

func withPrefix(pattern, prefix string) string {
	method, path, _ := strings.Cut(pattern, " ")
	return method + " " + prefix + path
}

// secure adds security headers to every response.
func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin-allow-popups")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' https://telegram.org; style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' "+s.socketSources(r)+"; "+
			"frame-ancestors https://web.telegram.org https://*.telegram.org; base-uri 'none'; form-action 'none'; object-src 'none'")
		if strings.Contains(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// publicHosts returns the host of the public WebApp link (the tunnel's
// name), or nothing while there is none.
func (s *Server) publicHosts() []string {
	u, err := url.Parse(s.host.WebAppURL())
	if err != nil || u.Host == "" {
		return nil
	}
	return []string{u.Host}
}

// socketSources lists the WebSocket origins the page may connect to. Not
// every WebView counts ws:/wss: as 'self', so hosts are named. The tunnel
// rewrites the Host header to the local listen address (cloudflared
// --http-host-header), so r.Host alone is not the name the phone used: the
// public host of the WebApp link is named as well.
func (s *Server) socketSources(r *http.Request) string {
	hosts := append([]string{r.Host}, s.publicHosts()...)
	var b strings.Builder
	seen := map[string]bool{}
	for _, h := range hosts {
		h = strings.ToLower(h)
		if h == "" || seen[h] || strings.ContainsAny(h, " ;,'\"\r\n") {
			continue
		}
		seen[h] = true
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("wss://" + h + " ws://" + h)
	}
	return b.String()
}

func (s *Server) staticHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" || r.URL.Path == "/index.html":
			w.Header().Set("Cache-Control", "no-cache")
		case strings.HasPrefix(r.URL.Path, "/assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		s.static.ServeHTTP(w, r)
	})
}

type ctxKey int

const sessionKey ctxKey = 1

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if t, ok := strings.CutPrefix(h, "Bearer "); ok {
		return strings.TrimSpace(t)
	}
	return ""
}

type access int

const (
	accessLocked   access = iota // a valid session is enough
	accessUnlocked               // PIN / Face ID given in this session
	accessElevated               // ...and recently (risky actions)
)

// authed requires a valid session and the given level of access.
func (s *Server) authed(h http.HandlerFunc, level access) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.host.Sessions().Get(bearer(r))
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized", s.t("err.session_expired"))
			return
		}
		if level >= accessUnlocked && !s.gate(w, sess) {
			return
		}
		if level == accessElevated && !s.elevated(sess) {
			writeErr(w, http.StatusForbidden, "elevation_required", s.t("err.confirm"))
			return
		}
		ctx := context.WithValue(r.Context(), sessionKey, sess)
		h(w, r.WithContext(ctx))
	})
}

// gate lets a session through only once it is unlocked. Without any PIN or
// Face ID the computer must not be controllable at all, so the WebApp first
// asks to create a PIN.
func (s *Server) gate(w http.ResponseWriter, sess auth.Session) bool {
	switch {
	case !core.NeedsSecondFactor(s.host.Store().Secrets()):
		writeErr(w, http.StatusForbidden, "setup_required", s.t("err.setup_required"))
		return false
	case !sess.Unlocked:
		writeErr(w, http.StatusForbidden, "locked", s.t("err.locked"))
		return false
	}
	return true
}

func (s *Server) elevated(sess auth.Session) bool {
	return core.NeedsSecondFactor(s.host.Store().Secrets()) && sess.Elevated(time.Now())
}

func session(r *http.Request) auth.Session {
	sess, _ := r.Context().Value(sessionKey).(auth.Session)
	return sess
}

func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" && net.ParseIP(ip) != nil {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "message": msg})
}

// fail answers 400 with err's message, in the admin's language when it is
// one the panel shows (i18n.Error); other errors stay as they are.
func (s *Server) fail(w http.ResponseWriter, err error) {
	writeErr(w, http.StatusBadRequest, "failed", i18n.Message(s.host.Lang(), err))
}

// t translates key into the admin's language.
func (s *Server) t(key string, args ...any) string { return i18n.T(s.host.Lang(), key, args...) }

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid request body")
	}
	return nil
}

func (s *Server) audit(action, detail string, err error) {
	core.Audit(s.host, audit.SourceWebApp, action, detail, err)
}

// track registers an open WebSocket so Close can end it; the returned
// function unregisters it.
func (s *Server) track(c *websocket.Conn) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shutdown {
		return func() {}, false
	}
	s.sockets[c] = struct{}{}
	return func() {
		s.mu.Lock()
		delete(s.sockets, c)
		s.mu.Unlock()
	}, true
}
