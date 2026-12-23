package terminal

import (
	"bytes"
	"os/exec"
	"testing"
	"time"
)

func TestSanitizeReplay(t *testing.T) {
	in := "hello\x1b[0c\x1b[c\x1b[>0c\x1b[6n\x1b[?u\x1b[>0q\x1b]11;?\x1b\\\x1b]10;?\x07" +
		"\x1bP+q696e646e\x1b\\\x1b[?2026$p\x1b[14tworld\x1b[31mred\x1b[0m\x1b[?1;2c\x1b[2J"
	got := string(sanitizeReplay([]byte(in)))
	want := "helloworld\x1b[31mred\x1b[0m\x1b[?1;2c\x1b[2J"
	if got != want {
		t.Fatalf("sanitizeReplay:\n got %q\nwant %q", got, want)
	}
}

// A shell that waits for a DA1 answer must not hang when nobody is attached.
func TestAnswersDeviceAttributesWithoutViewer(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	// An empty home: a ~/.bashrc that execs another shell (fish) would leave
	// this bash script to a shell that cannot run it.
	t.Setenv("HOME", t.TempDir())
	m := NewManager(4, bash)
	defer m.Close()
	s, err := m.Create(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	// Ask DA1 and read the reply with a 3 s timeout, like fish does.
	script := `printf '\033[c'; IFS= read -rs -d c -t 3 reply && echo GOT-AN""SWER || echo NO-AN""SWER` + "\n"
	time.Sleep(300 * time.Millisecond)
	if err := s.Write([]byte(script)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		snap, _, detach := s.Attach()
		detach()
		if bytes.Contains(snap, []byte("GOT-ANSWER")) {
			if bytes.Contains(snap, []byte("\x1b[c")) {
				t.Fatal("replay still contains the query")
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	snap, _, detach := s.Attach()
	detach()
	t.Fatalf("no DA1 answer; output: %q", snap)
}

// fish 4 asks for DA1 at startup and waits up to 10 s for the answer.
func TestFishStartsWithoutViewer(t *testing.T) {
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish not installed")
	}
	m := NewManager(4, fish)
	defer m.Close()
	start := time.Now()
	s, err := m.Create(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := s.Write([]byte("echo READY-2\"\"3\r")); err != nil {
		t.Fatal(err)
	}
	for time.Since(start) < 8*time.Second {
		snap, _, detach := s.Attach()
		detach()
		if bytes.Contains(snap, []byte("READY-23")) {
			if bytes.Contains(snap, []byte("could not read response")) {
				t.Fatalf("fish waited for a DA1 answer (%v)", time.Since(start))
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("fish did not run the command within 8 s")
}
