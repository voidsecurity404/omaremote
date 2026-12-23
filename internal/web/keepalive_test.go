package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"omaremote/internal/core"
	"omaremote/internal/shellexec"
)

type jobHost struct {
	core.Host
	jobs *shellexec.Runner
}

func (h jobHost) Jobs() *shellexec.Runner { return h.jobs }
func (h jobHost) Changed()                {}

func TestLongCommandKeepsTheConnectionAlive(t *testing.T) {
	old := jobKeepAlive
	jobKeepAlive = 50 * time.Millisecond
	defer func() { jobKeepAlive = old }()
	s := &Server{host: jobHost{jobs: shellexec.NewRunner()}}
	w := httptest.NewRecorder()
	res := s.runJob(w, "bash", "", "sleep 0.4; echo ok", 5*time.Second)
	_ = json.NewEncoder(w).Encode(res)
	if !w.Flushed || !strings.HasPrefix(w.Body.String(), "  ") {
		t.Fatalf("nothing was sent while the command ran: %q", w.Body.String())
	}
	var got shellexec.Result
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Output != "ok\n" {
		t.Fatalf("result = %+v, %v", got, err)
	}
}
