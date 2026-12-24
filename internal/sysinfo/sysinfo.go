// Package sysinfo reads system statistics straight from /proc and /sys.
package sysinfo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"omaremote/internal/desktop"
)

// Snapshot is a point-in-time view of the machine.
type Snapshot struct {
	Hostname string        `json:"hostname"`
	Kernel   string        `json:"kernel"`
	OS       string        `json:"os"`
	Uptime   time.Duration `json:"uptime"`
	BootTime time.Time     `json:"boot_time"`
	Load     [3]float64    `json:"load"`
	CPU      CPU           `json:"cpu"`
	Memory   Memory        `json:"memory"`
	Disks    []Disk        `json:"disks"`
	Network  Network       `json:"network"`
	Temps    []Temp        `json:"temps"`
	Battery  *Battery      `json:"battery,omitempty"`
	GPU      []GPU         `json:"gpu,omitempty"`
	Users    int           `json:"users"`
}

// CPU usage.
type CPU struct {
	Model   string    `json:"model"`
	Cores   int       `json:"cores"`
	Percent float64   `json:"percent"`
	PerCore []float64 `json:"per_core"`
	FreqMHz float64   `json:"freq_mhz"`
}

// Memory usage in bytes.
type Memory struct {
	Total     uint64  `json:"total"`
	Used      uint64  `json:"used"`
	Available uint64  `json:"available"`
	Percent   float64 `json:"percent"`
	SwapTotal uint64  `json:"swap_total"`
	SwapUsed  uint64  `json:"swap_used"`
}

// Disk is a mounted filesystem.
type Disk struct {
	Mount   string  `json:"mount"`
	Device  string  `json:"device"`
	FSType  string  `json:"fstype"`
	Total   uint64  `json:"total"`
	Used    uint64  `json:"used"`
	Free    uint64  `json:"free"`
	Percent float64 `json:"percent"`
}

// Network throughput and addresses.
type Network struct {
	RxRate     float64     `json:"rx_rate"`
	TxRate     float64     `json:"tx_rate"`
	RxTotal    uint64      `json:"rx_total"`
	TxTotal    uint64      `json:"tx_total"`
	Interfaces []Interface `json:"interfaces"`
}

// Interface is a network interface that is up.
type Interface struct {
	Name  string   `json:"name"`
	Addrs []string `json:"addrs"`
}

// Temp is one sensor reading in °C.
type Temp struct {
	Label   string  `json:"label"`
	Celsius float64 `json:"celsius"`
}

// Battery state.
type Battery struct {
	Percent  int     `json:"percent"`
	Status   string  `json:"status"`
	PowerW   float64 `json:"power_w"`
	Plugged  bool    `json:"plugged"`
	TimeLeft string  `json:"time_left,omitempty"`
}

// GPU is a graphics adapter's load where the driver exposes it.
type GPU struct {
	Name    string  `json:"name"`
	Percent float64 `json:"percent"`
	Celsius float64 `json:"celsius,omitempty"`
}

// Sampler computes rates (CPU %, network speed) from successive readings.
type Sampler struct {
	mu       sync.Mutex
	cpuPrev  [][2]uint64 // per line of /proc/stat: busy, total
	cpuAt    time.Time
	netPrev  [2]uint64
	netAt    time.Time
	procPrev map[int]uint64
	procAt   time.Time
}

// NewSampler creates a sampler.
func NewSampler() *Sampler { return &Sampler{procPrev: map[int]uint64{}} }

// Snapshot gathers everything. A first call (or one long after the last)
// takes a short extra sample so rates are meaningful.
func (s *Sampler) Snapshot(ctx context.Context) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.cpuAt) > 30*time.Second {
		s.cpuPrev, s.cpuAt = readCPUTimes(), time.Now()
		s.netPrev, s.netAt = readNetTotals(), time.Now()
		select {
		case <-ctx.Done():
		case <-time.After(400 * time.Millisecond):
		}
	}
	var snap Snapshot
	snap.Hostname, _ = os.Hostname()
	snap.Kernel = strings.TrimSpace(readFile("/proc/sys/kernel/osrelease"))
	snap.OS = osName()
	if up, err := strconv.ParseFloat(strings.Fields(readFile("/proc/uptime") + " 0")[0], 64); err == nil {
		snap.Uptime = time.Duration(up) * time.Second
		snap.BootTime = time.Now().Add(-snap.Uptime).Truncate(time.Second)
	}
	if f := strings.Fields(readFile("/proc/loadavg")); len(f) >= 3 {
		for i := 0; i < 3; i++ {
			snap.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	// CPU
	cur := readCPUTimes()
	snap.CPU.Cores = runtime.NumCPU()
	snap.CPU.Model, snap.CPU.FreqMHz = cpuInfo()
	if len(cur) > 0 && len(s.cpuPrev) == len(cur) {
		for i := range cur {
			pct := cpuPercent(s.cpuPrev[i], cur[i])
			if i == 0 {
				snap.CPU.Percent = pct
			} else {
				snap.CPU.PerCore = append(snap.CPU.PerCore, pct)
			}
		}
	}
	s.cpuPrev, s.cpuAt = cur, time.Now()
	// Memory
	snap.Memory = readMemory()
	// Disks
	snap.Disks = readDisks()
	// Network
	nowNet := readNetTotals()
	dt := time.Since(s.netAt).Seconds()
	if dt > 0 && nowNet[0] >= s.netPrev[0] && nowNet[1] >= s.netPrev[1] && s.netPrev[0] > 0 {
		snap.Network.RxRate = float64(nowNet[0]-s.netPrev[0]) / dt
		snap.Network.TxRate = float64(nowNet[1]-s.netPrev[1]) / dt
	}
	snap.Network.RxTotal, snap.Network.TxTotal = nowNet[0], nowNet[1]
	s.netPrev, s.netAt = nowNet, time.Now()
	snap.Network.Interfaces = interfaces()
	snap.Temps = readTemps()
	snap.Battery = readBattery()
	snap.GPU = readGPU(ctx)
	snap.Users = countUsers()
	return snap
}

// cpuPercent is the busy share between two readings of {busy, total}. The
// kernel's counters can step back (suspend, a core going offline).
func cpuPercent(prev, cur [2]uint64) float64 {
	if cur[0] <= prev[0] || cur[1] <= prev[1] {
		return 0
	}
	return min(100, round1(100*float64(cur[0]-prev[0])/float64(cur[1]-prev[1])))
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

func readFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

func osName() string {
	for _, line := range strings.Split(readFile("/etc/os-release"), "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return "Linux"
}

func readCPUTimes() [][2]uint64 {
	var out [][2]uint64
	for _, line := range strings.Split(readFile("/proc/stat"), "\n") {
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 8 {
			continue
		}
		var vals []uint64
		for _, x := range f[1:] {
			v, _ := strconv.ParseUint(x, 10, 64)
			vals = append(vals, v)
		}
		// user nice system idle iowait irq softirq steal (guest counted in user)
		total := uint64(0)
		for i, v := range vals {
			if i < 8 {
				total += v
			}
		}
		idle := vals[3]
		if len(vals) > 4 {
			idle += vals[4]
		}
		out = append(out, [2]uint64{total - idle, total})
	}
	return out
}

var (
	cpuModelOnce sync.Once
	cpuModel     string
)

func cpuInfo() (string, float64) {
	cpuModelOnce.Do(func() {
		for _, line := range strings.Split(readFile("/proc/cpuinfo"), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "model name" {
				cpuModel = strings.TrimSpace(v)
				break
			}
		}
	})
	// Average current frequency across cores.
	matches, _ := filepath.Glob("/sys/devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq")
	sum, n := 0.0, 0
	for _, m := range matches {
		if v, err := strconv.ParseFloat(strings.TrimSpace(readFile(m)), 64); err == nil {
			sum += v
			n++
		}
	}
	if n == 0 {
		return cpuModel, 0
	}
	return cpuModel, round1(sum / float64(n) / 1000)
}

func readMemory() Memory {
	vals := map[string]uint64{}
	for _, line := range strings.Split(readFile("/proc/meminfo"), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, _ := strconv.ParseUint(f[0], 10, 64)
		vals[k] = n * 1024
	}
	m := Memory{Total: vals["MemTotal"], Available: vals["MemAvailable"], SwapTotal: vals["SwapTotal"]}
	if m.Total > m.Available {
		m.Used = m.Total - m.Available
	}
	if m.Total > 0 {
		m.Percent = round1(100 * float64(m.Used) / float64(m.Total))
	}
	if vals["SwapTotal"] > vals["SwapFree"] {
		m.SwapUsed = vals["SwapTotal"] - vals["SwapFree"]
	}
	return m
}

var realFS = map[string]bool{"ext4": true, "ext3": true, "btrfs": true, "xfs": true, "f2fs": true, "vfat": true, "exfat": true, "ntfs": true, "ntfs3": true, "zfs": true, "bcachefs": true, "fuseblk": true}

func readDisks() []Disk {
	var out []Disk
	seen := map[string]bool{}
	for _, line := range strings.Split(readFile("/proc/self/mounts"), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !realFS[f[2]] {
			continue
		}
		mount := strings.ReplaceAll(f[1], `\040`, " ")
		if strings.HasPrefix(mount, "/snap") || strings.HasPrefix(mount, "/var/lib/docker") {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(mount, &st); err != nil {
			continue
		}
		total := st.Blocks * uint64(st.Bsize)
		free := st.Bavail * uint64(st.Bsize)
		if total == 0 || st.Blocks-st.Bfree+st.Bavail == 0 {
			continue
		}
		// btrfs subvolumes of one device report identical numbers; show once.
		key := fmt.Sprintf("%s-%d-%d", f[0], total, free)
		if seen[key] {
			continue
		}
		seen[key] = true
		used := total - st.Bfree*uint64(st.Bsize)
		out = append(out, Disk{Mount: mount, Device: f[0], FSType: f[2], Total: total, Used: used, Free: free,
			Percent: round1(100 * float64(used) / float64(used+free))})
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i].Mount) < len(out[j].Mount) })
	return out
}

func readNetTotals() [2]uint64 {
	var rx, tx uint64
	for _, line := range strings.Split(readFile("/proc/net/dev"), "\n")[2:] {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "lo" || strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		r, _ := strconv.ParseUint(f[0], 10, 64)
		t, _ := strconv.ParseUint(f[8], 10, 64)
		rx += r
		tx += t
	}
	return [2]uint64{rx, tx}
}

func interfaces() []Interface {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []Interface
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || strings.HasPrefix(i.Name, "veth") {
			continue
		}
		addrs, _ := i.Addrs()
		var list []string
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLinkLocalUnicast() {
				list = append(list, ipn.IP.String())
			}
		}
		if len(list) > 0 {
			out = append(out, Interface{Name: i.Name, Addrs: list})
		}
	}
	return out
}

func readTemps() []Temp {
	var out []Temp
	hwmons, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	for _, h := range hwmons {
		name := strings.TrimSpace(readFile(filepath.Join(h, "name")))
		inputs, _ := filepath.Glob(filepath.Join(h, "temp*_input"))
		best := -1000.0
		for _, in := range inputs {
			v, err := strconv.ParseFloat(strings.TrimSpace(readFile(in)), 64)
			if err != nil || v <= 0 {
				continue
			}
			if c := v / 1000; c > best {
				best = c
			}
		}
		if best > -1000 && best < 150 {
			label := map[string]string{"coretemp": "CPU", "k10temp": "CPU", "zenpower": "CPU", "amdgpu": "GPU", "nvme": "NVMe", "acpitz": "ACPI", "iwlwifi_1": "Wi-Fi"}[name]
			if label == "" {
				label = name
			}
			out = append(out, Temp{Label: label, Celsius: round1(best)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label == "CPU" && out[j].Label != "CPU" })
	return out
}

// MaxTemp returns the hottest CPU/GPU reading.
func MaxTemp(ts []Temp) (Temp, bool) {
	var best Temp
	found := false
	for _, t := range ts {
		if (t.Label == "CPU" || t.Label == "GPU") && t.Celsius > best.Celsius {
			best, found = t, true
		}
	}
	return best, found
}

func readBattery() *Battery {
	bats, _ := filepath.Glob("/sys/class/power_supply/BAT*")
	if len(bats) == 0 {
		return nil
	}
	b := bats[0]
	pct, err := strconv.Atoi(strings.TrimSpace(readFile(filepath.Join(b, "capacity"))))
	if err != nil {
		return nil
	}
	bat := &Battery{Percent: pct, Status: strings.TrimSpace(readFile(filepath.Join(b, "status")))}
	if p, err := strconv.ParseFloat(strings.TrimSpace(readFile(filepath.Join(b, "power_now"))), 64); err == nil {
		bat.PowerW = round1(p / 1e6)
	} else {
		cur, e1 := strconv.ParseFloat(strings.TrimSpace(readFile(filepath.Join(b, "current_now"))), 64)
		volt, e2 := strconv.ParseFloat(strings.TrimSpace(readFile(filepath.Join(b, "voltage_now"))), 64)
		if e1 == nil && e2 == nil {
			bat.PowerW = round1(cur * volt / 1e12)
		}
	}
	acs, _ := filepath.Glob("/sys/class/power_supply/A[CD]*/online")
	for _, a := range acs {
		if strings.TrimSpace(readFile(a)) == "1" {
			bat.Plugged = true
		}
	}
	if bat.Status == "Charging" || bat.Status == "Full" {
		bat.Plugged = true
	}
	energy, e1 := strconv.ParseFloat(strings.TrimSpace(readFile(filepath.Join(b, "energy_now"))), 64)
	if e1 == nil && bat.PowerW > 0.5 && bat.Status == "Discharging" {
		hours := energy / 1e6 / bat.PowerW
		bat.TimeLeft = (time.Duration(hours*3600) * time.Second).Truncate(time.Minute).String()
	}
	return bat
}

func readGPU(ctx context.Context) []GPU {
	var out []GPU
	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]")
	for _, c := range cards {
		dev := filepath.Join(c, "device")
		if v, err := strconv.ParseFloat(strings.TrimSpace(readFile(filepath.Join(dev, "gpu_busy_percent"))), 64); err == nil {
			out = append(out, GPU{Name: "AMD " + filepath.Base(c), Percent: v})
		}
	}
	if desktop.Has("nvidia-smi") {
		b, err := desktop.Output(ctx, 3*time.Second, "nvidia-smi", "--query-gpu=name,utilization.gpu,temperature.gpu", "--format=csv,noheader,nounits")
		if err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				f := strings.Split(line, ",")
				if len(f) == 3 {
					p, _ := strconv.ParseFloat(strings.TrimSpace(f[1]), 64)
					t, _ := strconv.ParseFloat(strings.TrimSpace(f[2]), 64)
					out = append(out, GPU{Name: strings.TrimSpace(f[0]), Percent: p, Celsius: t})
				}
			}
		}
	}
	return out
}

func countUsers() int {
	entries, err := os.ReadDir("/run/systemd/users")
	if err != nil {
		return 0
	}
	return len(entries)
}

// Process is one running process.
type Process struct {
	PID     int     `json:"pid"`
	PPID    int     `json:"ppid"`
	Name    string  `json:"name"`
	User    string  `json:"user"`
	State   string  `json:"state"`
	CPU     float64 `json:"cpu"`
	RSS     uint64  `json:"rss"`
	Mem     float64 `json:"mem"`
	Command string  `json:"command"`
	Own     bool    `json:"own"`
}

var (
	userMu    sync.Mutex
	userCache = map[int]string{}
)

func userName(uid int) string {
	userMu.Lock()
	defer userMu.Unlock()
	if n, ok := userCache[uid]; ok {
		return n
	}
	name := strconv.Itoa(uid)
	f, err := os.Open("/etc/passwd")
	if err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			p := strings.Split(sc.Text(), ":")
			if len(p) > 2 && p[2] == strconv.Itoa(uid) {
				name = p[0]
				break
			}
		}
		f.Close()
	}
	userCache[uid] = name
	return name
}

var clkTck = 100.0

// Processes lists processes sorted by "cpu" or "mem", at most limit.
func (s *Sampler) Processes(ctx context.Context, sortBy string, limit int) []Process {
	s.mu.Lock()
	defer s.mu.Unlock()
	readAll := func() (map[int]uint64, []Process) {
		ticks := map[int]uint64{}
		var procs []Process
		entries, _ := os.ReadDir("/proc")
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			stat := readFile(filepath.Join("/proc", e.Name(), "stat"))
			r := strings.LastIndexByte(stat, ')')
			l := strings.IndexByte(stat, '(')
			if r < 0 || l < 0 {
				continue
			}
			name := stat[l+1 : r]
			f := strings.Fields(stat[r+1:])
			if len(f) < 22 {
				continue
			}
			ut, _ := strconv.ParseUint(f[11], 10, 64)
			st, _ := strconv.ParseUint(f[12], 10, 64)
			ppid, _ := strconv.Atoi(f[1])
			rssPages, _ := strconv.ParseUint(f[21], 10, 64)
			ticks[pid] = ut + st
			var info os.FileInfo
			info, _ = os.Stat(filepath.Join("/proc", e.Name()))
			uid := -1
			if info != nil {
				if sys, ok := info.Sys().(*syscall.Stat_t); ok {
					uid = int(sys.Uid)
				}
			}
			cmdline := readFile(filepath.Join("/proc", e.Name(), "cmdline"))
			cmdline = strings.TrimSpace(strings.ReplaceAll(cmdline, "\x00", " "))
			if len(cmdline) > 300 {
				cmdline = cmdline[:300] + "…"
			}
			procs = append(procs, Process{PID: pid, PPID: ppid, Name: name, State: f[0], RSS: rssPages * uint64(os.Getpagesize()),
				User: userName(uid), Command: cmdline, Own: uid == os.Getuid()})
		}
		return ticks, procs
	}
	if time.Since(s.procAt) > 30*time.Second {
		s.procPrev, _ = readAll()
		s.procAt = time.Now()
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
	ticks, procs := readAll()
	dt := time.Since(s.procAt).Seconds()
	mem := readMemory()
	for i := range procs {
		p := &procs[i]
		if prev, ok := s.procPrev[p.PID]; ok && dt > 0 && ticks[p.PID] >= prev {
			p.CPU = round1(float64(ticks[p.PID]-prev) / clkTck / dt * 100)
		}
		if mem.Total > 0 {
			p.Mem = round1(100 * float64(p.RSS) / float64(mem.Total))
		}
	}
	s.procPrev, s.procAt = ticks, time.Now()
	if sortBy == "mem" {
		sort.Slice(procs, func(i, j int) bool { return procs[i].RSS > procs[j].RSS })
	} else {
		sort.Slice(procs, func(i, j int) bool {
			if procs[i].CPU == procs[j].CPU {
				return procs[i].RSS > procs[j].RSS
			}
			return procs[i].CPU > procs[j].CPU
		})
	}
	if limit > 0 && len(procs) > limit {
		procs = procs[:limit]
	}
	return procs
}

// Kill sends sig (TERM or KILL) to pid. PID 1 and the daemon itself are refused.
func Kill(pid int, force bool) error {
	if pid <= 1 || pid == os.Getpid() {
		return errors.New("refusing to signal this process")
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	return syscall.Kill(pid, sig)
}

// HumanBytes formats a byte count.
func HumanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// HumanDuration formats an uptime like "3d 4h 12m".
func HumanDuration(d time.Duration) string {
	d = d.Truncate(time.Minute)
	days := int(d.Hours()) / 24
	h := int(d.Hours()) % 24
	m := int(d.Minutes()) % 60
	var b bytes.Buffer
	if days > 0 {
		fmt.Fprintf(&b, "%dd ", days)
	}
	if days > 0 || h > 0 {
		fmt.Fprintf(&b, "%dh ", h)
	}
	fmt.Fprintf(&b, "%dm", m)
	return b.String()
}
