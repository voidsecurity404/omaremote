// Package shellexec runs one-shot shell commands with a timeout, an output
// cap and cancellation, tracking each run as a job.
package shellexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"omaremote/internal/desktop"
)

// MaxOutput is the most output kept from one command.
const MaxOutput = 1 << 20

// Result of a finished command.
type Result struct {
	Output    string        `json:"output"`
	ExitCode  int           `json:"exit_code"`
	Duration  time.Duration `json:"duration"`
	TimedOut  bool          `json:"timed_out"`
	Cancelled bool          `json:"cancelled"`
	Truncated bool          `json:"truncated"`
	Err       string        `json:"error,omitempty"`
}

// Job is a running command.
type Job struct {
	ID      int64
	Command string
	Started time.Time
	cancel  context.CancelFunc
	stopped atomic.Bool
}

// Runner executes commands and tracks running jobs.
type Runner struct {
	mu   sync.Mutex
	jobs map[int64]*Job
	next atomic.Int64
}

// NewRunner creates a runner.
func NewRunner() *Runner { return &Runner{jobs: map[int64]*Job{}} }

// Start launches command in cwd with shell -c and calls done when it ends.
func (r *Runner) Start(shell, cwd, command string, timeout time.Duration, done func(Result)) *Job {
	ctx, cancel := context.WithCancel(context.Background())
	j := &Job{ID: r.next.Add(1), Command: command, Started: time.Now(), cancel: cancel}
	r.mu.Lock()
	r.jobs[j.ID] = j
	r.mu.Unlock()
	go func() {
		res := Run(ctx, shell, cwd, command, timeout)
		if j.stopped.Load() {
			res.Cancelled = true
		}
		r.mu.Lock()
		delete(r.jobs, j.ID)
		r.mu.Unlock()
		cancel()
		if done != nil {
			done(res)
		}
	}()
	return j
}

// Stop cancels a job. It reports whether the job was running.
func (r *Runner) Stop(id int64) bool {
	r.mu.Lock()
	j := r.jobs[id]
	r.mu.Unlock()
	if j == nil {
		return false
	}
	j.stopped.Store(true)
	j.cancel()
	return true
}

// StopAll cancels every job.
func (r *Runner) StopAll() {
	r.mu.Lock()
	jobs := make([]*Job, 0, len(r.jobs))
	for _, j := range r.jobs {
		jobs = append(jobs, j)
	}
	r.mu.Unlock()
	for _, j := range jobs {
		j.stopped.Store(true)
		j.cancel()
	}
}

// Count returns the number of running jobs.
func (r *Runner) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.jobs)
}

// Run executes command synchronously.
func Run(ctx context.Context, shell, cwd, command string, timeout time.Duration) Result {
	start := time.Now()
	if shell == "" {
		shell = "bash"
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := desktop.Command(ctx, shell, "-c", command)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = append(append([]string(nil), desktop.Env()...), "TERM=dumb", "NO_COLOR=1", "PAGER=cat", "GIT_PAGER=cat", "SYSTEMD_PAGER=")
	var buf capped
	buf.max = MaxOutput
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.Stdin = nil
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		// The command itself succeeded; something it left in the background
		// ("app &") still holds the output open.
		err = nil
	}
	res := Result{Output: buf.b.String(), Duration: time.Since(start).Round(time.Millisecond), Truncated: buf.truncated}
	if err != nil {
		var ee *exec.ExitError
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			res.TimedOut = true
			res.ExitCode = -1
		case errors.Is(ctx.Err(), context.Canceled):
			res.Cancelled = true
			res.ExitCode = -1
		case errors.As(err, &ee):
			res.ExitCode = ee.ExitCode()
		default:
			res.ExitCode = -1
			res.Err = err.Error()
		}
	}
	return res
}

// ResolveCd handles a "cd" command for a shell session that tracks its own
// directory. It returns the new directory and whether cmd was a cd.
func ResolveCd(cwd, cmd string) (string, bool, error) {
	cmd = strings.TrimSpace(cmd)
	if cmd != "cd" && !strings.HasPrefix(cmd, "cd ") {
		return cwd, false, nil
	}
	arg := strings.TrimSpace(strings.TrimPrefix(cmd, "cd"))
	if strings.ContainsAny(arg, ";&|`$(){}<>") {
		return cwd, false, nil // let the shell handle compound commands
	}
	arg = strings.Trim(arg, `"'`)
	home, _ := os.UserHomeDir()
	switch {
	case arg == "" || arg == "~":
		arg = home
	case strings.HasPrefix(arg, "~/"):
		arg = filepath.Join(home, arg[2:])
	case !filepath.IsAbs(arg):
		arg = filepath.Join(cwd, arg)
	}
	st, err := os.Stat(arg)
	if err != nil {
		return cwd, true, err
	}
	if !st.IsDir() {
		return cwd, true, fmt.Errorf("%s: not a directory", arg)
	}
	return filepath.Clean(arg), true, nil
}

type capped struct {
	mu        sync.Mutex
	b         bytes.Buffer
	max       int
	truncated bool
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	room := c.max - c.b.Len()
	if room <= 0 {
		c.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		c.b.Write(p[:room])
		c.truncated = true
		return len(p), nil
	}
	c.b.Write(p)
	return len(p), nil
}
