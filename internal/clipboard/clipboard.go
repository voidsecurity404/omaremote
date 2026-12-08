// Package clipboard reads and writes the Wayland clipboard.
package clipboard

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"omaremote/internal/desktop"
)

// Content is what the clipboard currently holds.
type Content struct {
	Text     string `json:"text,omitempty"`
	Image    []byte `json:"-"`
	MimeType string `json:"mime_type"`
	Empty    bool   `json:"empty"`
}

const maxText = 1 << 20

// Get returns the clipboard content, preferring text, then an image.
func Get(ctx context.Context) (Content, error) {
	if !desktop.Has("wl-paste") {
		return Content{}, errors.New("wl-paste is not installed")
	}
	types, err := desktop.Output(ctx, 3*time.Second, "wl-paste", "--list-types")
	if err != nil {
		return Content{Empty: true}, nil
	}
	list := strings.Fields(string(types))
	has := func(prefix string) string {
		for _, t := range list {
			if strings.HasPrefix(t, prefix) {
				return t
			}
		}
		return ""
	}
	if t := has("text/plain"); t != "" || has("UTF8_STRING") != "" || has("TEXT") != "" {
		b, err := desktop.Output(ctx, 3*time.Second, "wl-paste", "--no-newline", "--type", "text")
		if err != nil {
			return Content{}, err
		}
		if len(b) > maxText {
			b = b[:maxText]
		}
		return Content{Text: string(b), MimeType: "text/plain", Empty: len(b) == 0}, nil
	}
	for _, img := range []string{"image/png", "image/jpeg", "image/webp"} {
		if has(img) != "" {
			b, err := desktop.Output(ctx, 5*time.Second, "wl-paste", "--type", img)
			if err != nil {
				return Content{}, err
			}
			return Content{Image: b, MimeType: img}, nil
		}
	}
	return Content{Empty: true}, nil
}

// SetText replaces the clipboard with text.
func SetText(ctx context.Context, text string) error {
	if !desktop.Has("wl-copy") {
		return errors.New("wl-copy is not installed")
	}
	if len(text) > maxText {
		return errors.New("text is too long")
	}
	path, err := desktop.LookPath("wl-copy")
	if err != nil {
		return err
	}
	// wl-copy forks a child that keeps serving the clipboard. It must not be
	// in a process group that a timeout kills, and must not hold our pipes,
	// so stdout/stderr go to /dev/null and it gets its own session.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path)
	cmd.Env = desktop.Env()
	cmd.Stdin = strings.NewReader(text)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Run()
}
