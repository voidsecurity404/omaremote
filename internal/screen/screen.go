// Package screen captures screenshots, short screen recordings and webcam
// photos.
package screen

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"omaremote/internal/desktop"
	"omaremote/internal/hypr"
)

// Target selects what to capture.
type Target struct {
	// Output is a monitor name ("eDP-1"); empty captures every monitor.
	Output string
	// Window captures the focused window only.
	Window bool
}

// Options tune the encoded image.
type Options struct {
	JPEG    bool
	Quality int     // 1..100, JPEG only
	Scale   float64 // 0 < scale <= 1
}

var outputRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ErrUnavailable means a required program is missing.
var ErrUnavailable = errors.New("not available on this computer")

// Capture returns an encoded screenshot.
func Capture(ctx context.Context, t Target, o Options) ([]byte, error) {
	if !desktop.Has("grim") {
		return nil, fmt.Errorf("grim: %w", ErrUnavailable)
	}
	args := []string{}
	if o.JPEG {
		q := o.Quality
		if q <= 0 || q > 100 {
			q = 80
		}
		args = append(args, "-t", "jpeg", "-q", fmt.Sprint(q))
	} else {
		args = append(args, "-t", "png", "-l", "3")
	}
	if o.Scale > 0 && o.Scale < 1 {
		args = append(args, "-s", fmt.Sprintf("%.2f", o.Scale))
	}
	switch {
	case t.Window:
		w, err := hypr.ActiveWindow(ctx)
		if err != nil {
			return nil, err
		}
		if w == nil || w.Size[0] <= 0 || w.Size[1] <= 0 {
			return nil, errors.New("no focused window")
		}
		args = append(args, "-g", fmt.Sprintf("%d,%d %dx%d", w.At[0], w.At[1], w.Size[0], w.Size[1]))
	case t.Output != "":
		if !outputRe.MatchString(t.Output) {
			return nil, errors.New("invalid monitor name")
		}
		args = append(args, "-o", t.Output)
	}
	args = append(args, "-")
	return desktop.Output(ctx, 20*time.Second, "grim", args...)
}

// MonitorNames lists enabled monitors, focused first.
func MonitorNames(ctx context.Context) []hypr.Monitor {
	ms, err := hypr.Monitors(ctx)
	if err != nil {
		return nil
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].Focused && !ms[j].Focused })
	return ms
}

// Recorder records the screen with gpu-screen-recorder. One recording runs at a time.
type Recorder struct {
	mu      sync.Mutex
	running bool
	dir     string
}

// NewRecorder stores recordings under dir.
func NewRecorder(dir string) *Recorder { return &Recorder{dir: dir} }

// Busy reports whether a recording is in progress.
func (r *Recorder) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// Record captures seconds of video from output (empty = focused monitor)
// and returns the path of an MP4 sized to fit Telegram's 50 MB bot limit.
// The caller removes the file.
func (r *Recorder) Record(ctx context.Context, output string, seconds int, withAudio bool) (string, error) {
	if !desktop.Has("gpu-screen-recorder") {
		return "", fmt.Errorf("gpu-screen-recorder: %w", ErrUnavailable)
	}
	if seconds < 1 || seconds > 300 {
		return "", errors.New("duration must be between 1 and 300 seconds")
	}
	if output == "" {
		if ms := MonitorNames(ctx); len(ms) > 0 {
			output = ms[0].Name
		} else {
			output = "screen"
		}
	} else if !outputRe.MatchString(output) {
		return "", errors.New("invalid monitor name")
	}
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return "", errors.New("a recording is already in progress")
	}
	r.running = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(r.dir, fmt.Sprintf("record-%s.mp4", time.Now().Format("20060102-150405")))
	// Keep the file under ~45 MB: bitrate in kbit/s for the whole clip.
	kbps := 45 * 8 * 1000 / seconds
	if kbps > 8000 {
		kbps = 8000
	}
	if kbps < 500 {
		kbps = 500
	}
	args := []string{"-w", output, "-c", "mp4", "-f", "30", "-k", "h264", "-bm", "cbr", "-q", fmt.Sprint(kbps),
		"-cursor", "yes", "-fallback-cpu-encoding", "yes", "-o", path}
	if withAudio {
		args = append(args, "-a", "default_output", "-ac", "aac")
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := desktop.Command(cctx, "gpu-screen-recorder", args...)
	var stderr strings.Builder
	cmd.Stderr = &capWriter{b: &stderr, n: 8192}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		os.Remove(path)
		if err == nil {
			err = errors.New("recorder stopped early")
		}
		return "", fmt.Errorf("gpu-screen-recorder: %v %s", err, strings.TrimSpace(stderr.String()))
	case <-ctx.Done():
		_ = cmd.Process.Signal(syscall.SIGINT)
		<-done
		os.Remove(path)
		return "", ctx.Err()
	case <-timer.C:
	}
	// SIGINT makes the recorder finalise the MP4 container.
	_ = cmd.Process.Signal(syscall.SIGINT)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		cancel()
		<-done
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() == 0 {
		os.Remove(path)
		return "", fmt.Errorf("recording failed: %s", strings.TrimSpace(stderr.String()))
	}
	return path, nil
}

// CameraDevices lists V4L2 capture devices.
func CameraDevices() []string {
	matches, _ := filepath.Glob("/sys/class/video4linux/video*")
	var out []string
	for _, m := range matches {
		// index 0 is the capture node; metadata nodes have index 1.
		idx, _ := os.ReadFile(filepath.Join(m, "index"))
		if strings.TrimSpace(string(idx)) != "0" {
			continue
		}
		out = append(out, "/dev/"+filepath.Base(m))
	}
	sort.Strings(out)
	return out
}

var deviceRe = regexp.MustCompile(`^/dev/video[0-9]{1,3}$`)

// CameraPhoto grabs one JPEG frame from device (empty = first camera),
// skipping the first frames while exposure settles.
func CameraPhoto(ctx context.Context, device string) ([]byte, error) {
	if !desktop.Has("ffmpeg") {
		return nil, fmt.Errorf("ffmpeg: %w", ErrUnavailable)
	}
	if device == "" {
		devs := CameraDevices()
		if len(devs) == 0 {
			return nil, errors.New("no camera found")
		}
		device = devs[0]
	}
	if !deviceRe.MatchString(device) {
		return nil, errors.New("invalid camera device")
	}
	return desktop.Output(ctx, 20*time.Second, "ffmpeg", "-hide_banner", "-loglevel", "error",
		"-f", "v4l2", "-i", device, "-vf", `select=gte(n\,15)`, "-frames:v", "1",
		"-f", "image2", "-c:v", "mjpeg", "-q:v", "3", "pipe:1")
}

type capWriter struct {
	b *strings.Builder
	n int
}

func (c *capWriter) Write(p []byte) (int, error) {
	if room := c.n - c.b.Len(); room > 0 {
		if len(p) > room {
			c.b.Write(p[:room])
		} else {
			c.b.Write(p)
		}
	}
	return len(p), nil
}
