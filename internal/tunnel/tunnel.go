// Package tunnel publishes the local WebApp server on a public HTTPS URL,
// which Telegram requires for Mini Apps.
//
// The default provider runs a Cloudflare quick tunnel (no account needed):
// cloudflared prints a random https://*.trycloudflare.com URL, which is
// health-checked and then handed to the bot to set as the menu button.
// "manual" uses a URL the user already serves (own domain, Tailscale Funnel,
// ngrok…), "none" disables the WebApp.
package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"omaremote/internal/config"
	"omaremote/internal/core"
	"omaremote/internal/desktop"
)

// State is the tunnel's public state.
type State struct {
	State string
	URL   string // base URL without the path secret, e.g. https://x.trycloudflare.com
	Error string
}

// Manager runs one tunnel at a time.
type Manager struct {
	log      *slog.Logger
	onChange func(State)

	mu     sync.Mutex
	state  State
	cancel context.CancelFunc
	done   chan struct{}
}

// New creates a manager; onChange is called (from any goroutine) on changes.
func New(log *slog.Logger, onChange func(State)) *Manager {
	return &Manager{log: log, onChange: onChange, state: State{State: core.TunnelOff}}
}

// State returns the current state.
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *Manager) set(s State) {
	m.mu.Lock()
	changed := m.state != s
	m.state = s
	m.mu.Unlock()
	if changed && m.onChange != nil {
		m.onChange(s)
	}
}

// Start (re)starts the tunnel to localAddr ("127.0.0.1:port"). healthPath is
// fetched through the tunnel to know it really works end to end.
func (m *Manager) Start(cfg config.TunnelConfig, localAddr, healthPath string) {
	m.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.mu.Lock()
	m.cancel, m.done = cancel, done
	m.mu.Unlock()
	switch cfg.Provider {
	case config.TunnelNone:
		close(done)
		m.set(State{State: core.TunnelOff})
	case config.TunnelManual:
		base := strings.TrimRight(cfg.PublicURL, "/")
		m.set(State{State: core.TunnelStarting, URL: base})
		go func() {
			defer close(done)
			if err := waitHealthy(ctx, base+healthPath, 20*time.Second); err != nil && ctx.Err() == nil {
				// Still publish it: the URL may only be reachable from outside.
				m.set(State{State: core.TunnelReady, URL: base, Error: "health check failed: " + err.Error()})
				return
			}
			if ctx.Err() == nil {
				m.set(State{State: core.TunnelReady, URL: base})
			}
		}()
	default:
		go func() {
			defer close(done)
			m.runCloudflared(ctx, cfg, localAddr, healthPath)
		}()
	}
}

// Stop ends the tunnel and waits for it to exit.
func (m *Manager) Stop() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.cancel, m.done = nil, nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
		}
	}
	m.set(State{State: core.TunnelOff})
}

// FindCloudflared locates the cloudflared binary.
func FindCloudflared(configured string) (string, error) {
	if configured != "" {
		if st, err := os.Stat(configured); err == nil && !st.IsDir() {
			return configured, nil
		}
	}
	if p, err := desktop.LookPath("cloudflared"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{filepath.Join(home, ".local/bin/cloudflared"), filepath.Join(home, ".local/share/omaremote/bin/cloudflared")} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("cloudflared is not installed — run: sudo pacman -S cloudflared")
}

var (
	urlRe        = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	registeredRe = regexp.MustCompile(`(?i)registered tunnel connection`)
)

func (m *Manager) runCloudflared(ctx context.Context, cfg config.TunnelConfig, localAddr, healthPath string) {
	backoff := 3 * time.Second
	for ctx.Err() == nil {
		bin, err := FindCloudflared(cfg.CloudflaredPath)
		if err != nil {
			m.set(State{State: core.TunnelMissing, Error: err.Error()})
			// Check again later: the user may install it meanwhile.
			if !sleepCtx(ctx, 30*time.Second) {
				return
			}
			continue
		}
		m.set(State{State: core.TunnelStarting})
		started := time.Now()
		err = m.runOnce(ctx, bin, localAddr, healthPath)
		if ctx.Err() != nil {
			return
		}
		msg := "cloudflared exited"
		if err != nil {
			msg = err.Error()
		}
		m.log.Warn("tunnel stopped", "err", msg)
		m.set(State{State: core.TunnelError, Error: msg})
		if time.Since(started) > 5*time.Minute {
			backoff = 3 * time.Second
		}
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, 2*time.Minute)
	}
}

func (m *Manager) runOnce(ctx context.Context, bin, localAddr, healthPath string) error {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := desktop.Command(cctx, bin, "tunnel", "--no-autoupdate", "--edge-ip-version", "auto",
		"--url", "http://"+localAddr, "--http-host-header", localAddr, "--metrics", "127.0.0.1:0")
	cmd.Env = append(cmd.Env, "NO_AUTOUPDATE=true")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)

	urlCh := make(chan string, 1)
	regCh := make(chan struct{}, 1)
	var lastLine string
	var lineMu sync.Mutex
	go func() {
		// Wait closes the pipe, so it must come after the last line was read.
		defer func() {
			_, _ = io.Copy(io.Discard, stderr)
			exited <- cmd.Wait()
		}()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if isFailure(line) {
				lineMu.Lock()
				lastLine = line
				lineMu.Unlock()
			}
			if u := urlRe.FindString(line); u != "" {
				select {
				case urlCh <- u:
				default:
				}
			}
			if registeredRe.MatchString(line) {
				select {
				case regCh <- struct{}{}:
				default:
				}
			}
		}
	}()

	fail := func(err error) error {
		lineMu.Lock()
		defer lineMu.Unlock()
		if lastLine != "" {
			return errors.New(trimLog(lastLine))
		}
		return err
	}

	var base string
	select {
	case base = <-urlCh:
	case err := <-exited:
		return fail(err)
	case <-time.After(60 * time.Second):
		return fail(errors.New("cloudflared did not report a URL"))
	case <-ctx.Done():
		return nil
	}
	m.set(State{State: core.TunnelStarting, URL: base})
	select {
	case <-regCh:
	case err := <-exited:
		return fail(err)
	case <-time.After(45 * time.Second):
	case <-ctx.Done():
		return nil
	}
	// Do not let anything look the new name up before Cloudflare publishes
	// it (see dns.go).
	if err := waitPublished(ctx, strings.TrimPrefix(base, "https://"), 60*time.Second); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errNotPublished) {
			m.log.Warn("tunnel name still not in DNS after 60 s", "url", base)
		} else {
			// Port 53 blocked here: wait about as long as publishing takes.
			m.log.Info("cannot ask Cloudflare DNS directly; waiting instead", "err", err)
			if !sleepCtx(ctx, 20*time.Second) {
				return nil
			}
		}
	}
	if err := waitHealthy(ctx, base+healthPath, 60*time.Second); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		// Local DNS may lag behind; the phone usually resolves it fine.
		m.set(State{State: core.TunnelReady, URL: base, Error: "local health check failed: " + err.Error()})
	} else {
		m.set(State{State: core.TunnelReady, URL: base})
	}
	m.log.Info("tunnel ready", "url", base)

	// Watch: restart when the tunnel stops answering for a few minutes.
	dog := newWatchdog(time.Now())
	t := time.NewTicker(watchTick)
	defer t.Stop()
	for {
		select {
		case err := <-exited:
			return fail(err)
		case <-ctx.Done():
			return nil
		case <-t.C:
			if !dog.due(time.Now()) {
				continue
			}
			err := probe(ctx, base+healthPath)
			restart := dog.result(err == nil, time.Now())
			if err == nil {
				if st := m.State(); st.Error != "" {
					m.set(State{State: core.TunnelReady, URL: base})
				}
				continue
			}
			if restart {
				cancel()
				<-exited
				return errors.New("tunnel stopped answering; restarting")
			}
		}
	}
}

// isFailure reports whether a cloudflared log line explains a failure. Its
// final message ("failed to request quick Tunnel: …") carries no level.
func isFailure(line string) bool {
	return strings.Contains(line, " ERR ") || strings.Contains(line, "error") || strings.HasPrefix(line, "failed to ")
}

const (
	watchTick   = 10 * time.Second
	watchNormal = 90 * time.Second // between probes of a healthy tunnel
	watchFails  = 4
	wakeFails   = 6 // probes every tick after a wake-up: about a minute
)

// watchdog decides when to probe the tunnel and when to give up on it. After
// the computer slept the tunnel is often dead, so it is checked at once and
// in quick succession instead of over several minutes.
type watchdog struct {
	lastTick time.Time // wall clock: the monotonic one stops during sleep
	next     time.Time
	fails    int
	woke     bool
}

func newWatchdog(now time.Time) *watchdog {
	now = now.Round(0)
	return &watchdog{lastTick: now, next: now.Add(watchNormal)}
}

// due is called every tick and reports whether to probe now.
func (d *watchdog) due(now time.Time) bool {
	now = now.Round(0)
	if now.Sub(d.lastTick) > watchTick+45*time.Second {
		d.woke, d.fails, d.next = true, 0, now
	}
	d.lastTick = now
	return !now.Before(d.next)
}

// result records a probe and reports whether the tunnel must be restarted.
func (d *watchdog) result(ok bool, now time.Time) bool {
	now = now.Round(0)
	d.lastTick = now // a slow probe is not sleep
	if ok {
		d.fails, d.woke = 0, false
		d.next = now.Add(watchNormal)
		return false
	}
	d.fails++
	if d.woke {
		d.next = now
		return d.fails >= wakeFails
	}
	d.next = now.Add(watchNormal)
	return d.fails >= watchFails
}

func trimLog(s string) string {
	if i := strings.Index(s, "ERR "); i >= 0 {
		s = s[i+4:]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

var probeClient = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		DisableKeepAlives: true,
		DialContext:       dialQuick,
	},
}

func probe(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(b)) != "ok" {
		return errors.New(resp.Status)
	}
	return nil
}

func waitHealthy(ctx context.Context, url string, within time.Duration) error {
	deadline := time.Now().Add(within)
	var err error
	for time.Now().Before(deadline) {
		if err = probe(ctx, url); err == nil {
			return nil
		}
		if !sleepCtx(ctx, 2*time.Second) {
			return ctx.Err()
		}
	}
	if err == nil {
		err = errors.New("timed out")
	}
	return err
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
