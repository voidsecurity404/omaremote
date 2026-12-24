// Package update installs a newer release from GitHub, and goes back to the
// old one when the new one does not come up: whoever starts an update from
// their phone cannot repair the computer by hand.
package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"omaremote/internal/desktop"
	"omaremote/internal/i18n"
	"omaremote/internal/paths"
)

const maxArchive = 200 << 20

// Releases is the page the releases are taken from. Tests set another.
func Releases() string {
	if v := os.Getenv("OMAREMOTE_RELEASES"); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://github.com/voidsecurity404/omaremote/releases"
}

var tagRe = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)$`)
var numRe = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)`)

// Newer reports whether release latest is newer than the running version.
func Newer(current, latest string) bool {
	a, b := numRe.FindStringSubmatch(current), tagRe.FindStringSubmatch(latest)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return y > x
		}
	}
	return false
}

func client() *http.Client {
	secure := strings.HasPrefix(Releases(), "https://")
	return &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if secure && r.URL.Scheme != "https" {
			return errors.New("redirected to an insecure address")
		}
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
}

// Latest returns the tag of the newest release (v1.2.3).
func Latest(ctx context.Context) (string, error) {
	c := client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, Releases()+"/latest", nil)
	if err != nil {
		return "", err
	}
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	u, err := url.Parse(res.Header.Get("Location"))
	if err != nil || !tagRe.MatchString(path.Base(u.Path)) {
		return "", fmt.Errorf("no release found (HTTP %d)", res.StatusCode)
	}
	return path.Base(u.Path), nil
}

// Target is the program file an update replaces.
func Target() string { return filepath.Join(paths.Home(), ".local/bin/omaremote") }

// Possible reports whether this installation can update itself: only the one
// made by scripts/install.sh can (a package belongs to pacman).
func Possible() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return exe == Target() || strings.TrimSuffix(exe, " (deleted)") == Target()
}

func get(ctx context.Context, u string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	res, err := client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", path.Base(u), res.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(res.Body, limit+1))
	if err == nil && n > limit {
		err = errors.New("the download is too large")
	}
	return err
}

// Fetch downloads release tag, checks it against its SHA-256 sum, unpacks it
// and tries its program. It returns the unpacked folder.
func Fetch(ctx context.Context, tag string) (string, error) {
	if !tagRe.MatchString(tag) {
		return "", fmt.Errorf("invalid version %q", tag)
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	name := "omaremote-" + tag + "-linux-" + arch
	base := Releases() + "/download/" + tag + "/"
	var sums strings.Builder
	if err := get(ctx, base+"SHA256SUMS", &sums, 1<<20); err != nil {
		return "", err
	}
	want := ""
	for _, l := range strings.Split(sums.String(), "\n") {
		if f := strings.Fields(l); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name+".tar.gz" {
			want = strings.ToLower(f[0])
		}
	}
	if len(want) != 64 {
		return "", errors.New("the release has no checksum for this computer")
	}
	dir := filepath.Join(paths.CacheDir(), "update")
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := paths.EnsureDir(dir); err != nil {
		return "", err
	}
	file := filepath.Join(dir, "release.tar.gz")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	err = get(ctx, base+name+".tar.gz", io.MultiWriter(f, h), maxArchive)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return "", i18n.Err("err.update_sum")
	}
	if err := unpack(file, dir, name); err != nil {
		return "", err
	}
	stage := filepath.Join(dir, name)
	// A program that does not even start here must not replace this one.
	out, err := desktop.Output(ctx, 10*time.Second, filepath.Join(stage, "bin/omaremote"), "version")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(string(out), "omaremote "+tag) {
		return "", fmt.Errorf("the download is not %s", tag)
	}
	return stage, nil
}

// unpack writes the plain files and folders below root of a .tar.gz to dir.
func unpack(file, dir, root string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	t := tar.NewReader(io.LimitReader(z, 2*maxArchive))
	for {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if !filepath.IsLocal(name) || (name != root && !strings.HasPrefix(name, root+"/")) {
			return fmt.Errorf("unexpected file %q in the release", h.Name)
		}
		p := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			var w *os.File
			if w, err = os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_EXCL, os.FileMode(h.Mode&0o755)|0o600); err == nil {
				_, err = io.Copy(w, t)
				if cerr := w.Close(); err == nil {
					err = cerr
				}
			}
		default:
			err = fmt.Errorf("unexpected kind of file %q in the release", h.Name)
		}
		if err != nil {
			return err
		}
	}
}

// Begin replaces the running service with the unpacked release. The work is
// done outside the service, which is restarted on the way.
func Begin(ctx context.Context, stage, from, to string) error {
	args := []string{"--user", "--collect", "--quiet", "--unit=omaremote-update"}
	for _, k := range []string{"OMAREMOTE_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "OMAREMOTE_UPDATE_WAIT"} {
		if v := os.Getenv(k); v != "" {
			args = append(args, "--setenv="+k+"="+v)
		}
	}
	args = append(args, "--setenv=PATH="+desktop.Getenv("PATH"), Helper(stage), "apply-update", stage, from, to)
	_, err := desktop.Output(ctx, 15*time.Second, "systemd-run", args...)
	return err
}

// Helper is the program that carries the update out.
func Helper(stage string) string { return filepath.Join(stage, "bin/omaremote") }

// kept are the files an update may change, saved so that it can be undone.
func kept() map[string]string {
	conf := os.Getenv("XDG_CONFIG_HOME")
	if conf == "" {
		conf = filepath.Join(paths.Home(), ".config")
	}
	b := filepath.Join(paths.StateDir(), "before-update")
	return map[string]string{
		Target(): filepath.Join(b, "omaremote"),
		filepath.Join(conf, "systemd/user/omaremote.service"): filepath.Join(b, "omaremote.service"),
		filepath.Join(paths.ConfigDir(), "config.json"):       filepath.Join(b, "config.json"),
	}
}

func copyFile(from, to string) error {
	st, err := os.Stat(from)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	tmp := to + ".new" // a running program cannot be written over
	if err := os.WriteFile(tmp, b, st.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}

// Apply installs the release in stage and waits for healthy. When that does
// not come true the previous version is put back.
func Apply(stage string, healthy func() error) error {
	for f, b := range kept() {
		if err := copyFile(f, b); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
	}
	cmd := exec.Command("bash", filepath.Join(stage, "scripts/install.sh"), "--no-widget", Helper(stage))
	out, err := cmd.CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		err = fmt.Errorf("%w: %s", err, lines[len(lines)-1])
	} else {
		err = healthy()
	}
	if err == nil {
		return nil
	}
	for f, b := range kept() {
		if rerr := copyFile(b, f); rerr != nil {
			err = fmt.Errorf("%w (and %s could not be put back: %v)", err, filepath.Base(f), rerr)
		}
	}
	for _, a := range [][]string{{"daemon-reload"}, {"reset-failed", "omaremote.service"}, {"restart", "omaremote.service"}} {
		_ = exec.Command("systemctl", append([]string{"--user"}, a...)...).Run()
	}
	return err
}
