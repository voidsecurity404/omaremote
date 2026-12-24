// Package tasks runs commands in the background and on a schedule, and keeps
// what became of them, so that a long build or a nightly job does not need
// anybody watching.
package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"omaremote/internal/desktop"
	"omaremote/internal/i18n"
	"omaremote/internal/paths"
	"omaremote/internal/power"
)

// Kinds of work.
const (
	Shell   = "shell"
	Claude  = "claude"  // a prompt for a Claude Code run of its own
	Process = "process" // waits for a running process to end
	Power   = "power"   // plans only
)

// States of a run.
const (
	Running = "running"
	Done    = "done"
	Failed  = "failed"
	Stopped = "stopped" // ended by the user
	Lost    = "lost"    // omaremote or the computer stopped under it
)

const (
	maxRunning = 8
	maxRuns    = 40
	maxPlans   = 50
	maxCommand = 8 << 10
	keepLive   = 64 << 10 // output kept while running
	keepDone   = 24 << 10 // and afterwards
	maxTime    = 24 * time.Hour
	// A plan whose time passed while the computer slept still runs when it is
	// not later than this. Power actions must not surprise anybody.
	lateRun   = 2 * time.Hour
	latePower = 2 * time.Minute
)

// Run is one piece of work, running or finished.
type Run struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Command string    `json:"command"`
	Plan    string    `json:"plan,omitempty"`
	State   string    `json:"state"`
	Exit    int       `json:"exit_code"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Notify  bool      `json:"notify"`
	Output  string    `json:"output,omitempty"`
}

// Plan is work to do at a time of the computer's clock: once on Date, or on
// each of Days (0 is Sunday; none means every day).
type Plan struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Command string    `json:"command"` // the power action for Power
	Time    string    `json:"time"`    // 15:04
	Date    string    `json:"date,omitempty"`
	Days    []int     `json:"days"`
	Enabled bool      `json:"enabled"`
	Next    time.Time `json:"next,omitzero"`
	Last    time.Time `json:"last,omitzero"`
}

// Env is what the manager needs from the daemon. Its functions are called
// without the manager's lock.
type Env struct {
	Shell     func() string
	ClaudeCmd func() string
	ClaudeDir func() string
	Power     func(action string) error
	// Finished is called for every run that ended by itself.
	Finished func(Run)
	// Missed is called for a plan whose time passed too long ago.
	Missed  func(Plan, time.Time)
	Changed func()
	Active  func() bool // plans rest while remote access is off
}

type live struct {
	cancel  context.CancelFunc
	stopped string // the state to end in when it was cancelled
	out     tail
	done    chan struct{}
}

// Manager owns the runs and plans.
type Manager struct {
	env  Env
	log  *slog.Logger
	file string

	mu    sync.Mutex
	plans []Plan
	runs  []Run // oldest first
	live  map[string]*live
	seq   int64
	lost  []Run
}

type saved struct {
	Plans []Plan `json:"plans"`
	Runs  []Run  `json:"runs"`
}

// New loads the saved plans and runs from file.
func New(file string, env Env, log *slog.Logger) *Manager {
	m := &Manager{env: env, log: log, file: file, live: map[string]*live{}, seq: time.Now().UnixMilli()}
	var s saved
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &s); err != nil {
			log.Warn("tasks file is damaged; starting without it", "err", err)
			_ = os.Rename(file, file+".broken")
			s = saved{}
		}
	}
	m.plans, m.runs = s.Plans, s.Runs
	for i := range m.runs {
		if r := &m.runs[i]; r.State == Running {
			r.State, r.Exit = Lost, -1
			if r.Ended.IsZero() {
				r.Ended = time.Now()
			}
			m.lost = append(m.lost, *r)
		}
	}
	now := time.Now()
	for i := range m.plans {
		if p := &m.plans[i]; p.Next.IsZero() || p.Next.After(now) {
			p.Next = p.next(now)
		}
	}
	return m
}

// TakeLost returns, once, the runs that a restart cut off.
func (m *Manager) TakeLost() []Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.lost
	m.lost = nil
	if l != nil {
		m.saveLocked()
	}
	return l
}

func (m *Manager) saveLocked() {
	b, err := json.Marshal(saved{m.plans, m.runs})
	if err == nil {
		err = paths.WriteFile(m.file, b)
	}
	if err != nil {
		m.log.Warn("tasks not saved", "err", err)
	}
}

func (m *Manager) newID() string {
	m.seq++
	return strconv.FormatInt(m.seq, 36)
}

// List returns the plans and the runs (newest first, without output).
func (m *Manager) List() ([]Plan, []Run) {
	m.mu.Lock()
	defer m.mu.Unlock()
	plans := append([]Plan{}, m.plans...)
	runs := make([]Run, 0, len(m.runs))
	for _, r := range slices.Backward(m.runs) {
		r.Output = ""
		runs = append(runs, r)
	}
	return plans, runs
}

// Get returns one run with its output so far.
func (m *Manager) Get(id string) (Run, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runs {
		if r.ID == id {
			if l := m.live[id]; l != nil {
				r.Output = l.out.text(keepLive)
			}
			return r, true
		}
	}
	return Run{}, false
}

// Count is the number of runs under way.
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.live)
}

func title(name, command string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name, _, _ = strings.Cut(strings.TrimSpace(command), "\n")
	}
	if r := []rune(name); len(r) > 60 {
		name = string(r[:59]) + "…"
	}
	return name
}

// Start runs command (or, for Claude, a prompt) in the background.
func (m *Manager) Start(kind, name, command string, notify bool) (Run, error) {
	return m.start(kind, name, command, notify, "")
}

func (m *Manager) start(kind, name, command string, notify bool, plan string) (Run, error) {
	if strings.TrimSpace(command) == "" {
		return Run{}, i18n.Err("err.command_required")
	}
	if len(command) > maxCommand {
		return Run{}, i18n.Err("err.task_long")
	}
	var cmd *exec.Cmd
	var limit time.Duration
	ctx, cancel := context.WithCancel(context.Background())
	switch kind {
	case Shell:
		cmd, limit = desktop.Command(ctx, m.env.Shell(), "-c", command), maxTime
		cmd.Env = append(append([]string(nil), cmd.Env...), "TERM=dumb", "NO_COLOR=1", "PAGER=cat", "GIT_PAGER=cat", "SYSTEMD_PAGER=")
	case Claude:
		// Print mode asks nothing: what it may not do, it leaves undone.
		cmd, limit = desktop.Command(ctx, m.env.ClaudeCmd(), "-p", "--permission-mode", "acceptEdits"), 3*time.Hour
		cmd.Stdin = strings.NewReader(command)
		cmd.Dir = m.env.ClaudeDir()
	default:
		cancel()
		return Run{}, fmt.Errorf("unknown kind of task %q", kind)
	}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	r := Run{Name: title(name, command), Kind: kind, Command: command, Notify: notify, Plan: plan}
	return m.launch(r, cancel, func(l *live) (string, int) {
		cmd.Stdout, cmd.Stderr = &l.out, &l.out
		timedOut := false
		timer := time.AfterFunc(limit, func() {
			m.mu.Lock()
			timedOut = true
			m.mu.Unlock()
			cancel()
		})
		defer timer.Stop()
		err := cmd.Run()
		if ctx.Err() != nil && cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // whatever ignored the polite request
		}
		m.mu.Lock()
		late := timedOut
		m.mu.Unlock()
		var ee *exec.ExitError
		switch {
		case late:
			fmt.Fprintf(&l.out, "\n[stopped after %s]", limit)
			return Failed, -1
		case err == nil, errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil:
			return Done, 0
		case errors.As(err, &ee):
			return Failed, ee.ExitCode()
		}
		fmt.Fprintf(&l.out, "%v", err)
		return Failed, -1
	})
}

// WatchProcess waits for a process to end.
func (m *Manager) WatchProcess(pid int) (Run, error) {
	name, born, ok := procIdentity(pid)
	if !ok {
		return Run{}, i18n.Err("err.process_gone")
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := Run{Name: name, Kind: Process, Command: strconv.Itoa(pid), Notify: true}
	return m.launch(r, cancel, func(*live) (string, int) {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return Stopped, -1
			case <-t.C:
				// The number may be given to another process later.
				if _, b, ok := procIdentity(pid); !ok || b != born {
					return Done, 0
				}
			}
		}
	})
}

// procIdentity returns a process's name and start time.
func procIdentity(pid int) (name, born string, ok bool) {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", "", false
	}
	s := string(b)
	i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if i < 0 || j < i {
		return "", "", false
	}
	f := strings.Fields(s[j+1:])
	if len(f) < 20 || f[0] == "Z" {
		return "", "", false // a zombie has ended
	}
	return s[i+1 : j], f[19], true
}

func (m *Manager) launch(r Run, cancel context.CancelFunc, work func(*live) (string, int)) (Run, error) {
	m.mu.Lock()
	if len(m.live) >= maxRunning {
		m.mu.Unlock()
		cancel()
		return Run{}, i18n.Err("err.task_limit", maxRunning)
	}
	r.ID, r.State, r.Started = m.newID(), Running, time.Now()
	l := &live{cancel: cancel, done: make(chan struct{})}
	m.live[r.ID] = l
	m.runs = append(m.runs, r)
	for i := 0; len(m.runs) > maxRuns && i < len(m.runs); {
		if m.live[m.runs[i].ID] == nil {
			m.runs = slices.Delete(m.runs, i, i+1)
		} else {
			i++
		}
	}
	m.saveLocked()
	m.mu.Unlock()
	m.env.Changed()
	started := r // r belongs to the goroutine from here on
	go func() {
		defer close(l.done)
		state, code := work(l)
		cancel()
		m.mu.Lock()
		if l.stopped != "" {
			state, code = l.stopped, -1
		}
		r.State, r.Exit, r.Ended, r.Output = state, code, time.Now(), l.out.text(keepDone)
		delete(m.live, r.ID)
		for i := range m.runs {
			if m.runs[i].ID == r.ID {
				if state == Lost {
					m.runs[i].Output = r.Output // still "running" on disk: told after the restart
					m.runs[i].Ended = r.Ended
				} else {
					m.runs[i] = r
				}
			}
		}
		m.saveLocked()
		m.mu.Unlock()
		m.env.Changed()
		if state == Done || state == Failed {
			m.env.Finished(r)
		}
	}()
	return started, nil
}

func (m *Manager) stopWhere(state string, match func(id string) bool) int {
	m.mu.Lock()
	var ls []*live
	for id, l := range m.live {
		if match(id) {
			l.stopped = state
			l.cancel()
			ls = append(ls, l)
		}
	}
	m.mu.Unlock()
	deadline := time.After(4 * time.Second)
	for _, l := range ls {
		select {
		case <-l.done:
		case <-deadline:
			return len(ls)
		}
	}
	return len(ls)
}

// Stop ends a run. It reports whether it was running.
func (m *Manager) Stop(id string) bool {
	return m.stopWhere(Stopped, func(x string) bool { return x == id }) > 0
}

// StopAll ends every run.
func (m *Manager) StopAll() { m.stopWhere(Stopped, func(string) bool { return true }) }

// Close ends every run because the daemon stops; the next one reports them.
func (m *Manager) Close() { m.stopWhere(Lost, func(string) bool { return true }) }

// Clear forgets the finished runs.
func (m *Manager) Clear() {
	m.mu.Lock()
	m.runs = slices.DeleteFunc(m.runs, func(r Run) bool { return m.live[r.ID] == nil })
	m.saveLocked()
	m.mu.Unlock()
	m.env.Changed()
}

// --- plans --------------------------------------------------------------------

var timeRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func (p *Plan) check(now time.Time) error {
	p.Command = strings.TrimSpace(p.Command)
	if p.Command == "" {
		return i18n.Err("err.command_required")
	}
	if len(p.Command) > maxCommand {
		return i18n.Err("err.task_long")
	}
	switch p.Kind {
	case Shell, Claude:
	case Power:
		if !power.Valid(p.Command) {
			return fmt.Errorf("unknown power action %q", p.Command)
		}
	default:
		return fmt.Errorf("unknown kind of task %q", p.Kind)
	}
	if !timeRe.MatchString(p.Time) {
		return i18n.Err("err.plan_time")
	}
	slices.Sort(p.Days)
	p.Days = slices.Compact(p.Days)
	if p.Days == nil {
		p.Days = []int{}
	}
	for _, d := range p.Days {
		if d < 0 || d > 6 {
			return i18n.Err("err.plan_time")
		}
	}
	p.Name = title(p.Name, p.Command)
	p.Next = p.next(now)
	if p.Enabled && p.Next.IsZero() {
		return i18n.Err("err.plan_past")
	}
	return nil
}

// next is the first time after t, zero for none.
func (p *Plan) next(t time.Time) time.Time {
	t = t.Local()
	if p.Date != "" {
		at, err := time.ParseInLocation("2006-01-02 15:04", p.Date+" "+p.Time, time.Local)
		if err != nil || !at.After(t) {
			return time.Time{}
		}
		return at
	}
	hm, err := time.Parse("15:04", p.Time)
	if err != nil {
		return time.Time{}
	}
	for i := range 8 {
		at := time.Date(t.Year(), t.Month(), t.Day()+i, hm.Hour(), hm.Minute(), 0, 0, time.Local)
		if at.After(t) && (len(p.Days) == 0 || slices.Contains(p.Days, int(at.Weekday()))) {
			return at
		}
	}
	return time.Time{}
}

// SavePlan adds a plan (no ID) or replaces one.
func (m *Manager) SavePlan(p Plan) (Plan, error) {
	if err := p.check(time.Now()); err != nil {
		return p, err
	}
	m.mu.Lock()
	defer m.env.Changed()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.plans, func(x Plan) bool { return x.ID == p.ID })
	switch {
	case p.ID != "" && i < 0:
		return p, i18n.Err("err.task_gone")
	case i >= 0:
		p.Last = m.plans[i].Last
		m.plans[i] = p
	case len(m.plans) >= maxPlans:
		return p, i18n.Err("err.plan_limit", maxPlans)
	default:
		p.ID, p.Last = m.newID(), time.Time{}
		m.plans = append(m.plans, p)
	}
	m.saveLocked()
	return p, nil
}

// DeletePlan removes a plan.
func (m *Manager) DeletePlan(id string) bool {
	m.mu.Lock()
	n := len(m.plans)
	m.plans = slices.DeleteFunc(m.plans, func(p Plan) bool { return p.ID == id })
	ok := len(m.plans) < n
	if ok {
		m.saveLocked()
	}
	m.mu.Unlock()
	return ok
}

// RunPlan starts a plan's work now.
func (m *Manager) RunPlan(id string) error {
	m.mu.Lock()
	i := slices.IndexFunc(m.plans, func(p Plan) bool { return p.ID == id })
	if i < 0 {
		m.mu.Unlock()
		return i18n.Err("err.task_gone")
	}
	p := m.plans[i]
	m.mu.Unlock()
	return m.fire(p)
}

func (m *Manager) fire(p Plan) error {
	if p.Kind == Power {
		return m.env.Power(p.Command)
	}
	_, err := m.start(p.Kind, p.Name, p.Command, true, p.ID)
	return err
}

// Loop starts plans at their time until ctx ends.
func (m *Manager) Loop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if m.env.Active() {
				m.tick(time.Now().Round(0)) // the wall clock: it goes on during sleep
			}
		}
	}
}

func (m *Manager) tick(now time.Time) {
	type due struct {
		p    Plan
		at   time.Time
		busy bool
	}
	var list []due
	m.mu.Lock()
	for i := range m.plans {
		p := &m.plans[i]
		if !p.Enabled || p.Next.IsZero() || p.Next.After(now) {
			continue
		}
		d := due{p: *p, at: p.Next}
		for _, r := range m.runs {
			d.busy = d.busy || r.Plan == p.ID && m.live[r.ID] != nil
		}
		p.Next = p.next(now)
		if p.Next.IsZero() {
			p.Enabled = false // a one-time plan is over
		}
		p.Last = now
		list = append(list, d)
	}
	if list != nil {
		m.saveLocked() // before the work: a crash must not repeat it
	}
	m.mu.Unlock()
	for _, d := range list {
		limit := lateRun
		if d.p.Kind == Power {
			limit = latePower
		}
		if now.Sub(d.at) > limit {
			m.env.Missed(d.p, d.at)
			continue
		}
		if d.busy {
			m.log.Info("plan skipped: its last run is still under way", "plan", d.p.Name)
			continue
		}
		if err := m.fire(d.p); err != nil {
			m.env.Finished(Run{Name: d.p.Name, Kind: d.p.Kind, State: Failed, Exit: -1, Notify: true, Started: now, Ended: now, Output: err.Error()})
		}
	}
	if list != nil {
		m.env.Changed()
	}
}

// --- output ---------------------------------------------------------------------

// tail keeps the end of what is written to it.
type tail struct {
	mu  sync.Mutex
	b   []byte
	cut bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 2*keepLive {
		t.b = append([]byte(nil), t.b[len(t.b)-keepLive:]...)
		t.cut = true
	}
	return len(p), nil
}

func (t *tail) text(limit int) string {
	t.mu.Lock()
	b, cut := t.b, t.cut
	if len(b) > limit {
		b, cut = b[len(b)-limit:], true
	}
	s := string(b)
	t.mu.Unlock()
	s = strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\r\n", "\n")
	if strings.Contains(s, "\r") {
		// A progress bar draws over itself: keep what it shows last.
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			l = strings.TrimRight(l, "\r")
			lines[i] = l[strings.LastIndexByte(l, '\r')+1:]
		}
		s = strings.Join(lines, "\n")
	}
	if cut {
		s = "…" + s
	}
	return s
}
