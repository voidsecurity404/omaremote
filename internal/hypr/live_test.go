package hypr

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Runs only against a real session (OMAREMOTE_LIVE_HYPR=1) and does nothing
// visible: the pointer is moved to where it already is, the active window
// is focused again, and `true` is started.
func TestLiveDispatch(t *testing.T) {
	if os.Getenv("OMAREMOTE_LIVE_HYPR") != "1" || !Available() {
		t.Skip("set OMAREMOTE_LIVE_HYPR=1 in a Hyprland session")
	}
	ctx := context.Background()
	b, err := Request(ctx, "cursorpos")
	if err != nil {
		t.Fatal(err)
	}
	xy := strings.Split(strings.ReplaceAll(strings.TrimSpace(string(b)), " ", ""), ",")
	x, _ := strconv.Atoi(xy[0])
	y, _ := strconv.Atoi(xy[1])
	if err := MoveCursor(ctx, x, y); err != nil {
		t.Fatalf("MoveCursor: %v", err)
	}
	var w struct{ Address string }
	if b, err := Request(ctx, "j/activewindow"); err == nil && json.Unmarshal(b, &w) == nil && w.Address != "" {
		if err := FocusWindow(ctx, w.Address); err != nil {
			t.Fatalf("FocusWindow: %v", err)
		}
	}
	if err := Exec(ctx, "true"); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	t.Logf("syntax: %d (1 classic, 2 lua)", syntax.Load())
}
