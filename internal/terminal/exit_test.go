package terminal

import (
	"testing"
	"time"
)

// A job left in the background keeps the terminal open; the session must end
// with the shell all the same.
func TestExitWithBackgroundJob(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := NewManager(4, "/bin/bash")
	defer m.Close()
	s, err := m.Create(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write([]byte("sleep 15 &\nexit 7\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	case <-time.After(6 * time.Second):
		t.Fatal("session still open after the shell exited")
	}
	if s.ExitCode() != 7 {
		t.Fatalf("exit code = %d", s.ExitCode())
	}
}
