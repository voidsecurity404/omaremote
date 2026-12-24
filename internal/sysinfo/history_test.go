package sysinfo

import (
	"path/filepath"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	f := filepath.Join(t.TempDir(), "h.json")
	h := NewHistory(f)
	now := time.Now()
	for i := 1800; i >= 0; i-- { // 30 hours, off for three of them
		if i > 300 && i < 480 {
			continue
		}
		h.add(Point{CPU: 50, Rx: 100}, now.Add(-time.Duration(i)*time.Minute))
	}
	h.save()
	h = NewHistory(f)
	if p := h.Since(time.Hour, 240); len(p) < 59 || len(p) > 61 {
		t.Fatal(len(p))
	}
	day := h.Since(24*time.Hour, 240)
	if len(day) > 250 || len(day) < 150 || day[0].CPU < 49.9 || day[0].CPU > 50.1 {
		t.Fatalf("%d points, %+v", len(day), day[0])
	}
	gap := int64(0)
	for i := 1; i < len(day); i++ {
		gap = max(gap, day[i].Time-day[i-1].Time)
	}
	if gap < 170*60 {
		t.Fatalf("the time it was off is hidden: %d s", gap)
	}
	a, n := readCPUTimes(), readNetTotals()
	time.Sleep(50 * time.Millisecond)
	if p := measure(a, readCPUTimes(), n, readNetTotals(), 50*time.Millisecond); p.Memory <= 0 || p.CPU < 0 || p.CPU > 100 {
		t.Fatalf("%+v", p)
	}
}
