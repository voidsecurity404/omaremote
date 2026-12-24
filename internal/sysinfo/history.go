package sysinfo

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"time"

	"omaremote/internal/paths"
)

// Point is the state of the machine over one minute.
type Point struct {
	Time    int64    `json:"t"` // unix seconds
	CPU     float64  `json:"cpu"`
	Memory  float64  `json:"mem"`
	Temp    *float64 `json:"temp,omitempty"`
	Battery *float64 `json:"bat,omitempty"`
	Rx      float64  `json:"rx"` // bytes per second
	Tx      float64  `json:"tx"`
}

const (
	historyStep = time.Minute
	historyKeep = 24 * time.Hour
	historySave = 10 // points between saves
)

// History remembers the last day, across restarts. It samples by itself, so
// that the rates do not depend on who else is looking.
type History struct {
	file string
	mu   sync.Mutex
	pts  []Point
}

// NewHistory loads what was saved in file.
func NewHistory(file string) *History {
	h := &History{file: file}
	if b, err := os.ReadFile(file); err == nil && json.Unmarshal(b, &h.pts) != nil {
		h.pts = nil
	}
	h.trim(time.Now())
	return h
}

func (h *History) trim(now time.Time) {
	from, to := now.Add(-historyKeep).Unix(), now.Add(time.Minute).Unix()
	keep := h.pts[:0]
	for _, p := range h.pts {
		if p.Time >= from && p.Time <= to {
			keep = append(keep, p)
		}
	}
	h.pts = keep
}

func (h *History) save() {
	h.mu.Lock()
	b, err := json.Marshal(h.pts)
	h.mu.Unlock()
	if err == nil {
		_ = paths.WriteFile(h.file, b)
	}
}

// Run samples until ctx ends.
func (h *History) Run(ctx context.Context) {
	defer h.save()
	cpu, net, at := readCPUTimes(), readNetTotals(), time.Now()
	t := time.NewTicker(historyStep)
	defer t.Stop()
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c, nw, now := readCPUTimes(), readNetTotals(), time.Now()
		h.add(measure(cpu, c, net, nw, now.Sub(at)), now)
		cpu, net, at = c, nw, now
		if n%historySave == 0 {
			h.save()
		}
	}
}

func measure(cpu0, cpu1 [][2]uint64, net0, net1 [2]uint64, dt time.Duration) Point {
	p := Point{Memory: readMemory().Percent}
	if len(cpu0) > 0 && len(cpu1) > 0 {
		p.CPU = cpuPercent(cpu0[0], cpu1[0])
	}
	if s := dt.Seconds(); s > 0 && net1[0] >= net0[0] && net1[1] >= net0[1] {
		p.Rx, p.Tx = float64(net1[0]-net0[0])/s, float64(net1[1]-net0[1])/s
	}
	if t, ok := MaxTemp(readTemps()); ok {
		p.Temp = &t.Celsius
	}
	if b := readBattery(); b != nil {
		v := float64(b.Percent)
		p.Battery = &v
	}
	return p
}

func (h *History) add(p Point, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p.Time = now.Unix()
	h.pts = append(h.pts, p)
	h.trim(now)
}

// Since returns the points of the last d, joined so that there are not many
// more than limit. Points are never joined across a gap.
func (h *History) Since(d time.Duration, limit int) []Point {
	h.mu.Lock()
	defer h.mu.Unlock()
	from := time.Now().Add(-d).Unix()
	var in []Point
	for _, p := range h.pts {
		if p.Time >= from {
			in = append(in, p)
		}
	}
	n := (len(in) + limit - 1) / limit
	if n <= 1 {
		return append([]Point{}, in...)
	}
	out := []Point{}
	for i := 0; i < len(in); {
		j := i + 1
		for j < len(in) && j-i < n && in[j].Time-in[j-1].Time < int64(3*historyStep/time.Second) {
			j++
		}
		out = append(out, join(in[i:j]))
		i = j
	}
	return out
}

func join(ps []Point) Point {
	o := Point{Time: ps[len(ps)-1].Time}
	var temp, bat float64
	var nt, nb int
	for _, p := range ps {
		k := float64(len(ps))
		o.CPU += p.CPU / k
		o.Memory += p.Memory / k
		o.Rx += p.Rx / k
		o.Tx += p.Tx / k
		if p.Temp != nil {
			temp, nt = temp+*p.Temp, nt+1
		}
		if p.Battery != nil {
			bat, nb = bat+*p.Battery, nb+1
		}
	}
	if nt > 0 {
		temp /= float64(nt)
		o.Temp = &temp
	}
	if nb > 0 {
		bat /= float64(nb)
		o.Battery = &bat
	}
	return o
}
