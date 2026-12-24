// Package paths resolves the XDG locations Omaremote keeps its files in.
//
// OMAREMOTE_HOME overrides every location (config, state, cache, runtime)
// with sub-directories of one folder, which tests and side-by-side
// instances use to stay isolated from the real installation.
package paths

import (
	"os"
	"path/filepath"
	"strconv"
)

const app = "omaremote"

func home() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "/tmp"
}

func override(sub string) (string, bool) {
	if root := os.Getenv("OMAREMOTE_HOME"); root != "" {
		return filepath.Join(root, sub), true
	}
	return "", false
}

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return filepath.Join(v, app)
	}
	return filepath.Join(home(), fallback, app)
}

// ConfigDir holds config.json and secrets.json.
func ConfigDir() string {
	if p, ok := override("config"); ok {
		return p
	}
	return xdg("XDG_CONFIG_HOME", ".config")
}

// StateDir holds the audit log and the ids of panel messages in the chat.
func StateDir() string {
	if p, ok := override("state"); ok {
		return p
	}
	return xdg("XDG_STATE_HOME", ".local/state")
}

// CacheDir holds short-lived captures (screenshots, recordings).
func CacheDir() string {
	if p, ok := override("cache"); ok {
		return p
	}
	return xdg("XDG_CACHE_HOME", ".cache")
}

// RuntimeDir holds the control socket. It lives in the per-user runtime
// directory (0700, tmpfs) when there is one.
func RuntimeDir() string {
	if p, ok := override("run"); ok {
		return p
	}
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		return filepath.Join(v, app)
	}
	uidDir := filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	if st, err := os.Stat(uidDir); err == nil && st.IsDir() {
		return filepath.Join(uidDir, app)
	}
	return filepath.Join(StateDir(), "run")
}

// ControlSocket is the daemon's local control endpoint.
func ControlSocket() string { return filepath.Join(RuntimeDir(), "control.sock") }

// Home returns the user's home directory.
func Home() string { return home() }

// EnsureDir creates dir with 0700 permissions and tightens an existing one.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// WriteFile replaces a 0600 file as a whole: after a crash or a power cut it
// holds either the old content or the new.
func WriteFile(path string, b []byte) error {
	if err := EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}
