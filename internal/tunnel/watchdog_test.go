package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWatchdog(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	// run ticks with a dead tunnel until the restart and returns how long it took.
	run := func(d *watchdog) time.Duration {
		from := now
		for i := 0; i < 200; i++ {
			now = now.Add(watchTick)
			if d.due(now) && d.result(false, now) {
				return now.Sub(from)
			}
		}
		t.Fatal("never restarted")
		return 0
	}
	if took := run(newWatchdog(now)); took != watchFails*watchNormal {
		t.Fatalf("awake: restarted after %v", took)
	}
	d := newWatchdog(now)
	now = now.Add(time.Hour) // asleep
	if !d.due(now) {
		t.Fatal("not probed right after waking up")
	}
	d.result(false, now)
	if took := run(d); took > 90*time.Second {
		t.Fatalf("after sleep: restarted after %v", took)
	}
	// One good answer goes back to the calm pace.
	d = newWatchdog(now)
	now = now.Add(time.Hour)
	d.due(now)
	d.result(true, now)
	if d.due(now.Add(watchTick)) {
		t.Fatal("still probing fast after a good answer")
	}
}

func TestRunOnceReportsTheReason(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "cloudflared")
	script := "#!/bin/sh\necho 'INF Requesting new quick Tunnel' >&2\necho 'failed to request quick Tunnel: no such host' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		err := (&Manager{}).runOnce(context.Background(), bin, "127.0.0.1:1", "/")
		if err == nil || !strings.Contains(err.Error(), "no such host") {
			t.Fatalf("err = %v", err)
		}
	}
}
