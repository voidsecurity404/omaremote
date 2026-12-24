// Package terminal hosts real PTY shell sessions that survive the WebApp
// being closed: reopening it reattaches and replays the scrollback, much
// like tmux.
package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"omaremote/internal/config"
	"omaremote/internal/desktop"
)

const (
	scrollback = 256 << 10
	// IdleTimeout ends a session nobody has looked at for this long.
	IdleTimeout = 24 * time.Hour
)

// KindClaude marks the Claude Code session the daemon keeps running.
const KindClaude = "claude"

// Info describes a session for listings.
type Info struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Kind     string    `json:"kind"` // "" for a shell, KindClaude for the kept session
	Created  time.Time `json:"created"`
	Clients  int       `json:"clients"`
	Exited   bool      `json:"exited"`
	ExitCode int       `json:"exit_code"`
	Cols     int       `json:"cols"`
	Rows     int       `json:"rows"`
}

// Session is one PTY with its shell.
type Session struct {
	id      string
	title   string
	kind    string
	created time.Time
	cmd     *exec.Cmd
	pty     *os.File
	mgr     *Manager

	mu       sync.Mutex
	buf      []byte
	modes    map[int]bool // set by output no longer in buf (see modes.go)
	clients  map[chan []byte]struct{}
	exited   bool
	exitCode int
	lastSeen time.Time
	watchers int // viewers with the terminal on their screen
	cols     int
	rows     int
	done     chan struct{}
}

// Manager owns all sessions.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	max      int
	starting int // sessions being started (counted against max)
	shell    string
	// OnChange fires when sessions start, end, or gain/lose viewers.
	OnChange func()
	stop     chan struct{}
}

// NewManager creates a manager allowing max sessions running shell
// (empty: the shell the user's terminal emulator starts).
func NewManager(max int, shell string) *Manager {
	if shell == "" {
		shell = desktop.InteractiveShell()
	}
	m := &Manager{sessions: map[string]*Session{}, max: max, shell: shell, stop: make(chan struct{})}
	go m.reaper()
	return m
}

// SetLimits updates the session cap and shell for new sessions.
func (m *Manager) SetLimits(max int, shell string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if max > 0 {
		m.max = max
	}
	if shell != "" {
		m.shell = shell
	} else {
		m.shell = desktop.InteractiveShell()
	}
}

func (m *Manager) changed() {
	if m.OnChange != nil {
		go m.OnChange()
	}
}

// Create starts a new session.
func (m *Manager) Create(cols, rows int) (*Session, error) {
	m.mu.Lock()
	running := m.starting
	for _, s := range m.sessions {
		if s.kind == "" && !s.isExited() {
			running++
		}
	}
	if running >= m.max {
		m.mu.Unlock()
		return nil, fmt.Errorf("too many terminals (limit %d)", m.max)
	}
	// Count this one while it starts, so two requests at once cannot both
	// pass the limit.
	m.starting++
	shell := m.shell
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.starting--
		m.mu.Unlock()
	}()

	home, _ := os.UserHomeDir()
	return m.start("", filepath.Base(shell), exec.Command(shell, "-l"), home, cols, rows)
}

// CreateKept starts a program the daemon keeps running. Such a session does
// not count against the terminal limit and does not end for being idle.
func (m *Manager) CreateKept(kind, dir, path string, args ...string) (*Session, error) {
	return m.start(kind, kind, exec.Command(path, args...), dir, 80, 24)
}

func (m *Manager) start(kind, title string, cmd *exec.Cmd, dir string, cols, rows int) (*Session, error) {
	cols, rows = clampSize(cols, rows)
	cmd.Dir = dir
	env := append([]string(nil), desktop.Env()...)
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor", "OMAREMOTE=1")
	id := config.RandomHex(8)
	cmd.Env = append(env, "OMAREMOTE_TERMINAL="+id)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	s := &Session{
		id: id, title: title, kind: kind, created: time.Now(), cmd: cmd, pty: f, mgr: m,
		clients: map[chan []byte]struct{}{}, lastSeen: time.Now(), cols: cols, rows: rows,
		done: make(chan struct{}),
	}
	m.mu.Lock()
	m.sessions[s.id] = s
	m.mu.Unlock()
	eof := make(chan struct{})
	go s.readLoop(eof)
	go s.waitLoop(eof)
	m.changed()
	return s, nil
}

// Get finds a session.
func (m *Manager) Get(id string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

// List returns all sessions, oldest first.
func (m *Manager) List() []Info {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	out := make([]Info, 0, len(list))
	for _, s := range list {
		out = append(out, s.Info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// Viewers counts attached clients across sessions.
func (m *Manager) Viewers() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.sessions {
		s.mu.Lock()
		n += len(s.clients)
		s.mu.Unlock()
	}
	return n
}

// Running counts live shells (not the kept Claude session, which always runs).
func (m *Manager) Running() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.sessions {
		if s.kind == "" && !s.isExited() {
			n++
		}
	}
	return n
}

// Kill ends a session and forgets it.
func (m *Manager) Kill(id string) bool {
	m.mu.Lock()
	s := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if s == nil {
		return false
	}
	s.terminate()
	m.changed()
	return true
}

// KillAll ends every session.
func (m *Manager) KillAll() int {
	m.mu.Lock()
	list := m.sessions
	m.sessions = map[string]*Session{}
	m.mu.Unlock()
	// At once: each may take a few seconds to go.
	var wg sync.WaitGroup
	for _, s := range list {
		wg.Add(1)
		go func() { defer wg.Done(); s.terminate() }()
	}
	wg.Wait()
	if len(list) > 0 {
		m.changed()
	}
	return len(list)
}

// Close stops the reaper and kills everything.
func (m *Manager) Close() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
	m.KillAll()
}

func (m *Manager) reaper() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
		}
		m.mu.Lock()
		var stale []string
		for id, s := range m.sessions {
			s.mu.Lock()
			idle := s.kind == "" && len(s.clients) == 0 && time.Since(s.lastSeen) > IdleTimeout
			gone := s.exited && len(s.clients) == 0 && time.Since(s.lastSeen) > 10*time.Minute
			s.mu.Unlock()
			if idle || gone {
				stale = append(stale, id)
			}
		}
		m.mu.Unlock()
		for _, id := range stale {
			m.Kill(id)
		}
	}
}

func clampSize(cols, rows int) (int, int) {
	if cols < 10 {
		cols = 80
	}
	if rows < 3 {
		rows = 24
	}
	if cols > 500 {
		cols = 500
	}
	if rows > 300 {
		rows = 300
	}
	return cols, rows
}

// ID returns the session id.
func (s *Session) ID() string { return s.id }

// Done is closed when the shell exits.
func (s *Session) Done() <-chan struct{} { return s.done }

// Info returns a description.
func (s *Session) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Info{ID: s.id, Title: s.title, Kind: s.kind, Created: s.created, Clients: len(s.clients), Exited: s.exited, ExitCode: s.exitCode, Cols: s.cols, Rows: s.rows}
}

func (s *Session) isExited() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited
}

// ExitCode returns the shell's exit status once Done is closed.
func (s *Session) ExitCode() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitCode
}

// exitDrain is how long output is still read after the shell has exited while
// a background job keeps the terminal open.
const exitDrain = 500 * time.Millisecond

func (s *Session) readLoop(eof chan<- struct{}) {
	defer close(eof)
	b := make([]byte, 32<<10)
	for {
		n, err := s.pty.Read(b)
		if n > 0 {
			chunk := append([]byte(nil), b[:n]...)
			s.mu.Lock()
			s.keep(chunk)
			// Nobody is attached to answer the shell's startup question, so
			// answer it here (see queries.go).
			answer := len(s.clients) == 0 && daQuery.Match(chunk)
			for ch := range s.clients {
				select {
				case ch <- chunk:
				default:
					// A viewer that cannot keep up is dropped rather than
					// stalling the shell; it reattaches with the scrollback.
					delete(s.clients, ch)
					close(ch)
				}
			}
			s.mu.Unlock()
			if answer {
				_, _ = s.pty.Write(daAnswer)
			}
		}
		if err != nil {
			return
		}
	}
}

// waitLoop ends the session when the shell exits. It does not wait for the
// terminal's end of file: a job left in the background keeps that open.
func (s *Session) waitLoop(eof <-chan struct{}) {
	err := s.cmd.Wait()
	select {
	case <-eof:
	case <-time.After(exitDrain):
	}
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	s.mu.Lock()
	s.exited = true
	s.exitCode = code
	for ch := range s.clients {
		close(ch)
	}
	s.clients = map[chan []byte]struct{}{}
	s.lastSeen = time.Now()
	s.mu.Unlock()
	s.pty.Close()
	close(s.done)
	s.mgr.changed()
}

// Attach subscribes to output. It returns the scrollback so far, a channel of
// new output (closed when the viewer is dropped or the shell exits), and a
// detach function.
func (s *Session) Attach() ([]byte, <-chan []byte, func()) {
	ch := make(chan []byte, 512)
	s.mu.Lock()
	snapshot := s.replay()
	if s.exited {
		close(ch)
	} else {
		s.clients[ch] = struct{}{}
	}
	s.lastSeen = time.Now()
	s.mu.Unlock()
	s.mgr.changed()
	var once sync.Once
	return snapshot, ch, func() {
		once.Do(func() {
			s.mu.Lock()
			if _, ok := s.clients[ch]; ok {
				delete(s.clients, ch)
				close(ch)
			}
			s.lastSeen = time.Now()
			s.mu.Unlock()
			s.mgr.changed()
		})
	}
}

// Watch counts a viewer who has the terminal on the screen (+1) or looks
// away (-1): one can stay attached with the phone locked.
func (s *Session) Watch(delta int) {
	s.mu.Lock()
	s.watchers += delta
	s.mu.Unlock()
}

// Watched reports whether somebody is looking.
func (s *Session) Watched() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.watchers > 0
}

// Write sends keyboard input to the shell.
func (s *Session) Write(p []byte) error {
	if s.isExited() {
		return errors.New("session has exited")
	}
	_, err := s.pty.Write(p)
	return err
}

// Resize changes the terminal size.
func (s *Session) Resize(cols, rows int) error {
	cols, rows = clampSize(cols, rows)
	s.mu.Lock()
	s.cols, s.rows = cols, rows
	exited := s.exited
	s.mu.Unlock()
	if exited {
		return nil
	}
	return pty.Setsize(s.pty, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

func (s *Session) terminate() {
	if s.isExited() {
		return
	}
	if s.cmd.Process != nil {
		// The shell leads its own session (setsid by pty.Start); hang it up
		// like a closed terminal would, then make sure it is gone.
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGHUP)
		select {
		case <-s.done:
			return
		case <-time.After(2 * time.Second):
		}
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	}
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
	}
}
