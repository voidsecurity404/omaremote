package shellexec

import (
	"context"
	"testing"
	"time"
)

func TestBackgroundJobIsNotAFailure(t *testing.T) {
	r := Run(context.Background(), "bash", "", "echo started; sleep 5 &", 20*time.Second)
	if r.ExitCode != 0 || r.Err != "" || r.Output != "started\n" {
		t.Fatalf("result = %+v", r)
	}
	if r := Run(context.Background(), "bash", "", "sleep 5 & exit 3", 20*time.Second); r.ExitCode != 3 {
		t.Fatalf("result = %+v", r)
	}
	if r := Run(context.Background(), "bash", "", "sleep 5", 300*time.Millisecond); !r.TimedOut {
		t.Fatalf("result = %+v", r)
	}
}
