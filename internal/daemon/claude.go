package daemon

import (
	"context"
	"os"
	"sync"
	"time"

	"omaremote/internal/config"
	"omaremote/internal/core"
	"omaremote/internal/desktop"
	"omaremote/internal/terminal"
)

const (
	claudeRestart    = time.Second      // pause after a normal exit
	claudeRestartMax = time.Minute      // longest pause when it keeps failing
	claudeHealthy    = 10 * time.Second // an exit sooner than this is a failure
)

// hookProgram is the program Claude's hooks run; tests put another in place.
var hookProgram = os.Executable

// claudeKeeper keeps one Claude Code session running while remote access is
// on, so the Mini App's Claude tab always finds it.
type claudeKeeper struct {
	op     sync.Mutex // serialises start and stop
	cancel context.CancelFunc
	done   chan struct{}
	cfg    config.ClaudeConfig // what the running loop was started with

	mu     sync.Mutex
	id     string
	err    string
	dir    string // where the running session works
	answer string // Claude's last answer
}

func (k *claudeKeeper) set(id, err string) {
	k.mu.Lock()
	k.id, k.err = id, err
	k.mu.Unlock()
}

// Claude implements core.Host.
func (a *App) Claude() core.ClaudeState {
	cfg := a.store.Get().Claude
	a.claude.mu.Lock()
	defer a.claude.mu.Unlock()
	return core.ClaudeState{Enabled: cfg.Enabled, ID: a.claude.id, Dir: cfg.WorkDir(), Error: a.claude.err}
}

// syncClaude starts, stops or restarts the session to match the settings.
func (a *App) syncClaude() {
	k := &a.claude
	k.op.Lock()
	defer k.op.Unlock()
	cfg := a.store.Get().Claude
	a.mu.Lock()
	want := a.enabled && cfg.Enabled && a.ctx != nil && a.ctx.Err() == nil
	a.mu.Unlock()
	cfg.NoNotify = false // read when it matters; not a reason to restart
	if want && k.cancel != nil && k.cfg == cfg {
		return
	}
	a.stopClaudeLocked()
	if !want {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	k.cancel, k.done, k.cfg = cancel, make(chan struct{}), cfg
	go a.keepClaude(ctx, cfg, k.done)
}

func (a *App) stopClaude() {
	a.claude.op.Lock()
	defer a.claude.op.Unlock()
	a.stopClaudeLocked()
}

func (a *App) stopClaudeLocked() {
	k := &a.claude
	if k.cancel == nil {
		return
	}
	k.cancel()
	<-k.done
	k.cancel, k.done = nil, nil
}

// keepClaude runs Claude again whenever it ends, waiting longer each time it
// fails right away.
func (a *App) keepClaude(ctx context.Context, cfg config.ClaudeConfig, done chan<- struct{}) {
	defer close(done)
	defer a.claude.set("", "")
	command := cfg.Command
	if command == "" {
		command = "claude"
	}
	pause := claudeRestart
	for ctx.Err() == nil {
		started := time.Now()
		dir := cfg.WorkDir()
		resume := lastConversation(dir)
		reason, killed := a.runClaude(ctx, command, dir, resume)
		if ctx.Err() != nil {
			return
		}
		if reason == "" && !killed && time.Since(started) < claudeHealthy {
			if resume != "" {
				// The conversation is gone (or broken): begin a new one.
				a.log.Warn("claude could not go on with its conversation", "session", resume)
				saveConversation("", dir)
				a.claude.set("", "")
				continue
			}
			reason = core.ClaudeExited
		}
		if reason == "" {
			pause = claudeRestart
		} else {
			a.log.Warn("claude is not running", "reason", reason, "retry_in", pause)
		}
		a.claude.set("", reason)
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		if reason != "" {
			pause = min(2*pause, claudeRestartMax)
		}
	}
}

// runClaude runs one session to its end. It returns why it could not run, and
// whether it was ended from outside (restarted or revoked).
func (a *App) runClaude(ctx context.Context, command, dir, resume string) (reason string, killed bool) {
	path, err := desktop.LookPath(command)
	if err != nil {
		return core.ClaudeMissing, false
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return core.ClaudeBadDir, false
	}
	var args []string
	if exe, err := hookProgram(); err == nil {
		args = append(args, "--settings", claudeSettings(exe))
	}
	if resume != "" {
		args = append(args, "--resume", resume)
	}
	s, err := a.terms.CreateKept(terminal.KindClaude, dir, path, args...)
	if err != nil {
		a.log.Warn("claude did not start", "err", err)
		return core.ClaudeFailed, false
	}
	a.claude.mu.Lock()
	a.claude.id, a.claude.err, a.claude.dir = s.ID(), "", dir
	a.claude.mu.Unlock()
	select {
	case <-s.Done():
	case <-ctx.Done():
	}
	return "", !a.terms.Kill(s.ID())
}
