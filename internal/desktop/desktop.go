// Package desktop runs commands inside the user's graphical session.
//
// The daemon usually starts from systemd, which may miss the variables a
// Wayland tool needs (WAYLAND_DISPLAY, HYPRLAND_INSTANCE_SIGNATURE). They are
// rediscovered from the runtime directory on demand, so a Hyprland restart
// (which changes the instance signature) is followed automatically.
package desktop

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	envMu      sync.Mutex
	envCache   []string
	envExpires time.Time
)

// RuntimeDir returns XDG_RUNTIME_DIR, falling back to /run/user/<uid>.
func RuntimeDir() string {
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		return v
	}
	return filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
}

// HyprlandSignature returns the live Hyprland instance signature, or "".
func HyprlandSignature() string {
	if sig := os.Getenv("HYPRLAND_INSTANCE_SIGNATURE"); sig != "" {
		if _, err := os.Stat(filepath.Join(RuntimeDir(), "hypr", sig, ".socket.sock")); err == nil {
			return sig
		}
	}
	matches, _ := filepath.Glob(filepath.Join(RuntimeDir(), "hypr", "*", ".socket.sock"))
	type cand struct {
		sig string
		mod time.Time
	}
	var cands []cand
	for _, m := range matches {
		st, err := os.Stat(m)
		if err != nil {
			continue
		}
		cands = append(cands, cand{filepath.Base(filepath.Dir(m)), st.ModTime()})
	}
	if len(cands) == 0 {
		return ""
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].mod.After(cands[j].mod) })
	return cands[0].sig
}

func waylandDisplay() string {
	if v := os.Getenv("WAYLAND_DISPLAY"); v != "" {
		if _, err := os.Stat(filepath.Join(RuntimeDir(), v)); err == nil || filepath.IsAbs(v) {
			return v
		}
	}
	matches, _ := filepath.Glob(filepath.Join(RuntimeDir(), "wayland-*"))
	for _, m := range matches {
		if strings.HasSuffix(m, ".lock") {
			continue
		}
		if st, err := os.Stat(m); err == nil && st.Mode()&os.ModeSocket != 0 {
			return filepath.Base(m)
		}
	}
	return ""
}

// Env returns the environment for child processes.
func Env() []string {
	envMu.Lock()
	defer envMu.Unlock()
	if time.Now().Before(envExpires) && envCache != nil {
		return envCache
	}
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	rt := RuntimeDir()
	env["XDG_RUNTIME_DIR"] = rt
	if wd := waylandDisplay(); wd != "" {
		env["WAYLAND_DISPLAY"] = wd
	}
	if sig := HyprlandSignature(); sig != "" {
		env["HYPRLAND_INSTANCE_SIGNATURE"] = sig
	}
	if env["DBUS_SESSION_BUS_ADDRESS"] == "" {
		if _, err := os.Stat(filepath.Join(rt, "bus")); err == nil {
			env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + filepath.Join(rt, "bus")
		}
	}
	if env["XDG_SESSION_TYPE"] == "" {
		env["XDG_SESSION_TYPE"] = "wayland"
	}
	if env["XDG_CURRENT_DESKTOP"] == "" {
		env["XDG_CURRENT_DESKTOP"] = "Hyprland"
	}
	// Omarchy's helpers live here; a systemd unit may not have it on PATH.
	path := env["PATH"]
	for _, extra := range []string{filepath.Join(os.Getenv("HOME"), ".local/share/omarchy/bin"), "/usr/share/omarchy/bin", filepath.Join(os.Getenv("HOME"), ".local/bin"), "/usr/local/bin", "/usr/bin"} {
		if !strings.Contains(":"+path+":", ":"+extra+":") {
			if _, err := os.Stat(extra); err == nil {
				path = path + ":" + extra
			}
		}
	}
	env["PATH"] = strings.TrimPrefix(path, ":")
	if env["OMARCHY_PATH"] == "" {
		if _, err := os.Stat("/usr/share/omarchy"); err == nil {
			env["OMARCHY_PATH"] = "/usr/share/omarchy"
		}
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	envCache, envExpires = out, time.Now().Add(5*time.Second)
	return out
}

// Getenv reads one variable from Env().
func Getenv(key string) string {
	prefix := key + "="
	for _, kv := range Env() {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):]
		}
	}
	return ""
}

// LookPath finds a program on the session PATH.
func LookPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		return exec.LookPath(name)
	}
	for _, dir := range filepath.SplitList(Getenv("PATH")) {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// Has reports whether a program is installed.
func Has(name string) bool {
	_, err := LookPath(name)
	return err == nil
}

// Command builds a command in its own process group with the session env.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	path := name
	if p, err := LookPath(name); err == nil {
		path = p
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = Env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	return cmd
}

// ExitError carries stderr of a failed command.
type ExitError struct {
	Name   string
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	if msg == "" {
		return fmt.Sprintf("%s exited with status %d", e.Name, e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Name, msg)
}

// Output runs a command with a timeout and returns its stdout.
func Output(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	return OutputStdin(ctx, timeout, nil, name, args...)
}

// OutputStdin is Output with data fed to stdin.
func OutputStdin(ctx context.Context, timeout time.Duration, stdin []byte, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := Command(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &limitedWriter{w: &stderr, n: 64 << 10}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // it succeeded and left a background process behind
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return stdout.Bytes(), fmt.Errorf("%s: timed out after %s", name, timeout)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return stdout.Bytes(), &ExitError{Name: name, Code: ee.ExitCode(), Stderr: stderr.String()}
		}
		return stdout.Bytes(), err
	}
	return stdout.Bytes(), nil
}

// Start launches a detached program (an app, a URL opener).
func Start(name string, args ...string) error {
	path, err := LookPath(name)
	if err != nil {
		return err
	}
	cmd := exec.Command(path, args...)
	cmd.Env = Env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// Notify shows a desktop notification. It never blocks for long and never fails loudly.
func Notify(title, body string, urgent bool) {
	args := []string{"-a", "Omaremote", "-i", "network-wireless"}
	if urgent {
		args = append(args, "-u", "critical")
	}
	args = append(args, "--", title, body)
	go func() {
		_, _ = Output(context.Background(), 5*time.Second, "notify-send", args...)
	}()
}

// LoginShell returns the user's login shell from /etc/passwd.
func LoginShell() string {
	f, err := os.Open("/etc/passwd")
	if err == nil {
		defer f.Close()
		uid := strconv.Itoa(os.Getuid())
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Split(sc.Text(), ":")
			if len(fields) >= 7 && fields[2] == uid && fields[6] != "" {
				if _, err := os.Stat(fields[6]); err == nil {
					return fields[6]
				}
			}
		}
	}
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "/bin/bash"
}

// InteractiveShell returns the shell the user actually works in. Omarchy
// keeps bash as the login shell and lets the terminal emulator start another
// one (often fish), so the emulators' configs are checked first.
func InteractiveShell() string {
	home, _ := os.UserHomeDir()
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	for _, c := range []struct {
		file string
		re   *regexp.Regexp
	}{
		{"foot/foot.ini", regexp.MustCompile(`(?m)^\s*shell\s*=\s*(\S+)`)},
		{"alacritty/alacritty.toml", regexp.MustCompile(`(?m)^\s*(?:shell\s*=\s*\{[^}]*program\s*=|program\s*=)\s*"([^"]+)"`)},
		{"ghostty/config", regexp.MustCompile(`(?m)^\s*command\s*=\s*(\S+)`)},
		{"kitty/kitty.conf", regexp.MustCompile(`(?m)^\s*shell\s+(\S+)`)},
	} {
		b, err := os.ReadFile(filepath.Join(cfg, c.file))
		if err != nil {
			continue
		}
		if m := c.re.FindSubmatch(b); m != nil {
			if s := string(m[1]); validShell(s) {
				return s
			}
		}
	}
	return LoginShell()
}

// validShell accepts an absolute path listed in /etc/shells.
func validShell(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	if st, err := os.Stat(p); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		return false
	}
	b, err := os.ReadFile("/etc/shells")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == p {
			return true
		}
	}
	return false
}

type limitedWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if room := l.n - l.w.Len(); room > 0 {
		if len(p) > room {
			l.w.Write(p[:room])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil
}
