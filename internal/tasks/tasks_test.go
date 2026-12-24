package tasks

import (
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type rec struct {
	fin    chan Run
	missed chan string
	power  chan string
}

func manager(t *testing.T, file string) (*Manager, *rec) {
	r := &rec{make(chan Run, 20), make(chan string, 20), make(chan string, 20)}
	fake := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := New(file, Env{
		Shell: func() string { return "bash" }, ClaudeCmd: func() string { return fake }, ClaudeDir: func() string { return "/" },
		Power:    func(a string) error { r.power <- a; return nil },
		Finished: func(x Run) { r.fin <- x }, Missed: func(p Plan, _ time.Time) { r.missed <- p.Name },
		Changed: func() {}, Active: func() bool { return true },
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(m.StopAll)
	return m, r
}

func wait[T any](t *testing.T, c chan T, what string) (v T) {
	t.Helper()
	select {
	case v = <-c:
	case <-time.After(8 * time.Second):
		t.Fatal("no ", what)
	}
	return
}

func none[T any](t *testing.T, c chan T, what string) {
	t.Helper()
	select {
	case v := <-c:
		t.Fatalf("%s: %v", what, v)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestRuns(t *testing.T) {
	m, r := manager(t, filepath.Join(t.TempDir(), "tasks.json"))
	if _, err := m.Start(Shell, "", "printf '10%%\\r50%%\\r100%%\\ndone'; exit 3", true); err != nil {
		t.Fatal(err)
	}
	x := wait(t, r.fin, "end")
	if x.State != Failed || x.Exit != 3 || x.Output != "100%\ndone" {
		t.Fatalf("%+v", x)
	}
	// The end of a long output is what matters.
	_, _ = m.Start(Shell, "", "seq 1 200000", true)
	if x = wait(t, r.fin, "end"); x.State != Done || !strings.HasSuffix(x.Output, "200000\n") || len(x.Output) > keepDone+10 {
		t.Fatalf("state %s, %d bytes", x.State, len(x.Output))
	}
	// Something left in the background does not hold the task up.
	_, _ = m.Start(Shell, "", "sleep 30 & echo ok", true)
	if x = wait(t, r.fin, "end"); x.State != Done {
		t.Fatalf("%+v", x)
	}
	if _, err := m.Start(Shell, "", "  ", true); err == nil {
		t.Fatal("empty command accepted")
	}
}

func TestStopEndsEverything(t *testing.T) {
	m, r := manager(t, filepath.Join(t.TempDir(), "tasks.json"))
	pidfile := filepath.Join(t.TempDir(), "pid")
	x, _ := m.Start(Shell, "", "trap '' TERM; (trap '' TERM; echo $BASHPID >"+pidfile+"; while :; do sleep 0.1; done) & wait; sleep 60", true)
	for i := 0; i < 100; i++ {
		if b, _ := os.ReadFile(pidfile); len(b) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := os.ReadFile(pidfile)
	if !m.Stop(x.ID) {
		t.Fatal("not running")
	}
	got, _ := m.Get(x.ID)
	if got.State != Stopped || m.Count() != 0 {
		t.Fatalf("%+v", got)
	}
	time.Sleep(200 * time.Millisecond)
	if exec.Command("kill", "-0", strings.TrimSpace(string(b))).Run() == nil {
		t.Fatal("a stubborn child is still running")
	}
	none(t, r.fin, "message about a task the user stopped")
	for range maxRunning {
		if _, err := m.Start(Shell, "", "sleep 30", true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Start(Shell, "", "true", true); err == nil {
		t.Fatal("no limit")
	}
}

func TestRestartTellsWhatWasCutOff(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tasks.json")
	m, r := manager(t, file)
	_, _ = m.Start(Shell, "build", "echo half; sleep 60", true)
	time.Sleep(300 * time.Millisecond)
	m.Close()
	none(t, r.fin, "message while stopping")
	m2, _ := manager(t, file)
	l := m2.TakeLost()
	if len(l) != 1 || l[0].State != Lost || l[0].Output != "half\n" || m2.TakeLost() != nil {
		t.Fatalf("%+v", l)
	}
	m3, _ := manager(t, file)
	if l := m3.TakeLost(); l != nil {
		t.Fatalf("told twice: %+v", l)
	}
	// A damaged file must not keep the daemon from starting.
	_ = os.WriteFile(file, []byte(`{"plans":[{"id`), 0o600)
	m4, _ := manager(t, file)
	if p, runs := m4.List(); len(p)+len(runs) != 0 {
		t.Fatal("read a damaged file")
	}
}

func TestProcessWatch(t *testing.T) {
	m, r := manager(t, filepath.Join(t.TempDir(), "tasks.json"))
	c := exec.Command("sleep", "60")
	_ = c.Start()
	if _, err := m.WatchProcess(c.Process.Pid); err != nil {
		t.Fatal(err)
	}
	none(t, r.fin, "ended too early")
	_ = c.Process.Signal(syscall.SIGKILL)
	_ = c.Wait()
	if x := wait(t, r.fin, "end"); x.Name != "sleep" || x.State != Done {
		t.Fatalf("%+v", x)
	}
	if _, err := m.WatchProcess(c.Process.Pid); err == nil {
		t.Fatal("watching a process that is gone")
	}
}

func TestNext(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	time.Local, _ = time.LoadLocation("Europe/Berlin")
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		p          Plan
		from, want string
	}{
		{Plan{Time: "09:00"}, "2026-12-24 08:00", "2026-12-24 09:00"},
		{Plan{Time: "09:00"}, "2026-12-24 09:00", "2026-12-25 09:00"},
		{Plan{Time: "09:00", Days: []int{1}}, "2026-12-24 08:00", "2026-12-28 09:00"}, // a Thursday
		{Plan{Time: "09:00", Days: []int{4}}, "2026-12-24 10:00", "2026-12-31 09:00"},
		{Plan{Time: "12:00"}, "2026-10-24 12:00", "2026-10-25 12:00"}, // the night the clocks change
		{Plan{Time: "10:00", Date: "2027-01-02"}, "2026-12-24 08:00", "2027-01-02 10:00"},
	} {
		if got := c.p.next(at(c.from)); !got.Equal(at(c.want)) {
			t.Errorf("%+v from %s: %s, want %s", c.p, c.from, got, c.want)
		}
	}
	if p := (Plan{Time: "10:00", Date: "2026-01-02"}); !p.next(at("2026-12-24 08:00")).IsZero() {
		t.Error("a past date has a next time")
	}
}

func TestPlans(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tasks.json")
	m, r := manager(t, file)
	for _, bad := range []Plan{
		{Kind: Shell, Command: "true", Time: "25:00"}, {Kind: Shell, Command: "", Time: "10:00"}, {Kind: Power, Command: "explode", Time: "10:00"},
		{Kind: Shell, Command: "true", Time: "10:00", Days: []int{7}}, {Kind: Shell, Command: "true", Time: "10:00", Date: "2020-01-01", Enabled: true}, {ID: "zz", Kind: Shell, Command: "true", Time: "10:00"},
	} {
		if _, err := m.SavePlan(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	save := func(p Plan) Plan {
		p.Enabled = true
		p, err := m.SavePlan(p)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	tomorrow := time.Now().AddDate(0, 0, 1)
	once := save(Plan{Name: "once", Kind: Claude, Command: "do it", Time: "10:00", Date: tomorrow.Format("2006-01-02")})
	m.tick(once.Next.Add(-time.Second))
	none(t, r.fin, "ran too early")
	m.tick(once.Next.Add(time.Second))
	if x := wait(t, r.fin, "run"); x.Output != "do it" || x.Plan != once.ID {
		t.Fatalf("%+v", x)
	}
	m.tick(once.Next.Add(time.Minute))
	none(t, r.fin, "ran twice")
	if p, _ := m.List(); p[0].Enabled {
		t.Fatal("a one-time plan stays on")
	}

	daily := save(Plan{Name: "daily", Kind: Shell, Command: "echo hi", Time: "10:00"})
	m.tick(daily.Next.Add(90 * time.Minute)) // the computer slept a little too long
	wait(t, r.fin, "late run")
	p, _ := m.List()
	m.tick(p[1].Next.Add(5 * time.Hour))
	if n := wait(t, r.missed, "missed notice"); n != "daily" {
		t.Fatal(n)
	}
	none(t, r.fin, "ran hours too late")

	// The computer is opened in the morning: the evening's shutdown must not happen.
	off := save(Plan{Kind: Power, Command: "shutdown", Time: "23:00"})
	m.DeletePlan(daily.ID)
	m.tick(off.Next.Add(9 * time.Minute))
	none(t, r.power, "a late shutdown")
	wait(t, r.missed, "missed notice")
	p, _ = m.List()
	m.tick(p[1].Next.Add(3 * time.Second))
	if a := wait(t, r.power, "shutdown"); a != "shutdown" {
		t.Fatal(a)
	}
	// Plans survive a restart.
	m2, _ := manager(t, file)
	if p, _ := m2.List(); len(p) != 2 || p[1].Next.IsZero() {
		t.Fatalf("%+v", p)
	}
}
