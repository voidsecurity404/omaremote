package sysinfo

import "testing"

func TestCPUPercentStaysInRange(t *testing.T) {
	for _, c := range []struct {
		prev, cur [2]uint64
		want      float64
	}{
		{[2]uint64{100, 1000}, [2]uint64{150, 1100}, 50},
		{[2]uint64{100, 1000}, [2]uint64{90, 1100}, 0}, // counters went back (suspend, core offline)
		{[2]uint64{100, 1000}, [2]uint64{150, 900}, 0},
		{[2]uint64{100, 1000}, [2]uint64{300, 1100}, 100},
		{[2]uint64{100, 1000}, [2]uint64{100, 1000}, 0},
	} {
		if got := cpuPercent(c.prev, c.cur); got != c.want {
			t.Errorf("cpuPercent(%v, %v) = %v, want %v", c.prev, c.cur, got, c.want)
		}
	}
}
