package web

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/config"
	"omaremote/internal/files"
	"omaremote/internal/i18n"
	"omaremote/internal/tasks"
)

func (s *Server) ok(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) }

// done audits an action and answers it.
func (s *Server) done(w http.ResponseWriter, action, detail string, v any, err error) {
	s.audit(action, detail, err)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	plans, runs := s.host.Tasks().List()
	writeJSON(w, http.StatusOK, map[string]any{"plans": plans, "runs": runs, "now": time.Now().Format("2006-01-02T15:04")})
}

func (s *Server) handleTaskStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		Command string `json:"command"`
		Notify  bool   `json:"notify"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	t, err := s.host.Tasks().Start(req.Kind, req.Name, req.Command, req.Notify)
	s.done(w, "task.start", req.Command, t, err)
}

func (s *Server) gone(w http.ResponseWriter) {
	writeErr(w, http.StatusNotFound, "not_found", s.t("err.task_gone"))
}

func (s *Server) handleTask(w http.ResponseWriter, r *http.Request) {
	t, ok := s.host.Tasks().Get(r.PathValue("id"))
	if !ok {
		s.gone(w)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTaskStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, _ := s.host.Tasks().Get(id)
	if !s.host.Tasks().Stop(id) {
		s.gone(w)
		return
	}
	s.audit("task.stop", t.Name, nil)
	s.ok(w)
}

func (s *Server) handleTasksClear(w http.ResponseWriter, r *http.Request) {
	s.host.Tasks().Clear()
	s.audit("task.clear", "", nil)
	s.ok(w)
}

func (s *Server) handleProcessWatch(w http.ResponseWriter, r *http.Request) {
	pid, err := strconv.Atoi(r.PathValue("pid"))
	if err != nil || pid <= 0 {
		s.fail(w, i18n.Err("err.invalid_pid"))
		return
	}
	t, err := s.host.Tasks().WatchProcess(pid)
	s.done(w, "process.watch", strconv.Itoa(pid), t, err)
}

func (s *Server) handlePlanSave(w http.ResponseWriter, r *http.Request) {
	var p tasks.Plan
	if err := readJSON(r, &p); err != nil {
		s.fail(w, err)
		return
	}
	p, err := s.host.Tasks().SavePlan(p)
	s.done(w, "plan.save", p.Name, p, err)
}

func (s *Server) handlePlanRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.done(w, "plan.run", id, map[string]bool{"ok": true}, s.host.Tasks().RunPlan(id))
}

func (s *Server) handlePlanDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.host.Tasks().DeletePlan(id) {
		s.gone(w)
		return
	}
	s.audit("plan.delete", id, nil)
	s.ok(w)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	h, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	h = max(1, min(h, 24))
	writeJSON(w, http.StatusOK, s.host.History().Since(time.Duration(h)*time.Hour, 240))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Health(r.Context()))
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Update(r.Context()))
}

func (s *Server) handleUpdateStart(w http.ResponseWriter, r *http.Request) {
	if err := s.host.StartUpdate(audit.SourceWebApp); err != nil {
		s.fail(w, err)
		return
	}
	s.ok(w)
}

func (s *Server) handleFileSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	hidden := q.Get("hidden") == "1" || (q.Get("hidden") == "" && s.host.Config().Files.ShowHidden)
	found, complete, err := files.Search(ctx, q.Get("path"), q.Get("q"), hidden)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": found, "complete": complete})
}

func (s *Server) handleClaudeDirs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.ClaudeDirs())
}

// handleClaudeDir moves Claude to another folder.
func (s *Server) handleClaudeDir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir string `json:"dir"`
	}
	if err := readJSON(r, &req); err != nil {
		s.fail(w, err)
		return
	}
	dir := strings.TrimSpace(req.Dir)
	if st, err := os.Stat(config.ExpandHome(dir)); dir == "" || err != nil || !st.IsDir() {
		s.fail(w, i18n.Err("err.no_dir"))
		return
	}
	_, err := s.host.Store().Update(func(c *config.Config) error { c.Claude.Dir = dir; return nil })
	if err == nil {
		s.host.SettingsChanged()
	}
	s.done(w, "claude.dir", dir, map[string]bool{"ok": true}, err)
}

func (s *Server) handlePrompts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Config().Prompts) // null: the page has its own
}

func (s *Server) handlePromptsSave(w http.ResponseWriter, r *http.Request) {
	var list []string
	if err := readJSON(r, &list); err != nil {
		s.fail(w, err)
		return
	}
	_, err := s.host.Store().Update(func(c *config.Config) error { c.Prompts = list; return nil })
	s.done(w, "claude.prompts", strconv.Itoa(len(list)), s.host.Config().Prompts, err)
}

// The files Claude edited, compared with what they were before.
func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.host.Changes().List(r.Context()))
}

func (s *Server) handleChange(w http.ResponseWriter, r *http.Request) {
	c, err := s.host.Changes().Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleChangeUndo(w http.ResponseWriter, r *http.Request) {
	var do func(string) (string, error)
	switch r.PathValue("what") {
	case "undo":
		do = s.host.Changes().Undo
	case "redo":
		do = s.host.Changes().Redo
	default:
		http.NotFound(w, r)
		return
	}
	path, err := do(r.PathValue("id"))
	s.done(w, "claude."+r.PathValue("what"), path, map[string]bool{"ok": true}, err)
}

func (s *Server) handleChangesAccept(w http.ResponseWriter, r *http.Request) {
	var ids []string
	if err := readJSON(r, &ids); err != nil {
		s.fail(w, err)
		return
	}
	s.done(w, "claude.accept", strconv.Itoa(len(ids)), map[string]bool{"ok": true}, s.host.Changes().Accept(ids))
}
