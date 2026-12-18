package web

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"omaremote/internal/hypr"
)

// Types into a throwaway foot window that writes what it gets to a file.
// Runs only with OMAREMOTE_LIVE_INPUT=1 in a Hyprland session with foot.
func TestLiveTypeText(t *testing.T) {
	if os.Getenv("OMAREMOTE_LIVE_INPUT") != "1" || !hypr.Available() {
		t.Skip("set OMAREMOTE_LIVE_INPUT=1 in a Hyprland session")
	}
	t.Setenv("LANG", "C") // the worst case a service can have
	t.Setenv("LC_ALL", "")
	out := filepath.Join(t.TempDir(), "typed.txt")
	title := "omaremote-livetest"
	ctx := context.Background()
	if err := hypr.Exec(ctx, "foot --title "+title+" sh -c 'stty -icanon; cat > "+out+"'"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cs, _ := hypr.Clients(ctx)
		for _, c := range cs {
			if c.Title == title && c.PID > 0 {
				_ = syscall.Kill(c.PID, syscall.SIGTERM)
			}
		}
	}()
	var target string
	for i := 0; i < 40 && !strings.Contains(target, title); i++ {
		time.Sleep(100 * time.Millisecond)
		target, _ = keyboardTarget(ctx)
	}
	if !strings.Contains(target, title) {
		t.Fatalf("focused window %q, not the test window", target)
	}
	want := "-k x salom o'zbek gʻ привет 123"
	for i := 0; i < 3; i++ {
		if err := typeText(ctx, want+"|"); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(500 * time.Millisecond)
	got, _ := os.ReadFile(out)
	if string(got) != strings.Repeat(want+"|", 3) {
		t.Fatalf("typed %q", got)
	}
}
