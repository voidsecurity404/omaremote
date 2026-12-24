package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/core"
	"omaremote/internal/i18n"
	"omaremote/internal/update"
	"omaremote/internal/version"
)

// UpdateResult is reported by the helper that carried an update out.
type UpdateResult struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Error string `json:"error"`
}

// Update implements core.Host: what is installed and what could be. GitHub is
// asked only when somebody opens the page, and at most every ten minutes.
func (a *App) Update(ctx context.Context) core.UpdateState {
	a.mu.Lock()
	st, checked := a.upd, a.updChecked
	a.mu.Unlock()
	if st.State == "" && time.Since(checked) > 10*time.Minute {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		latest, err := update.Latest(c)
		a.mu.Lock()
		if err == nil {
			a.upd.Latest, a.upd.CheckError, a.updChecked = latest, "", time.Now()
		} else {
			a.upd.CheckError = err.Error()
		}
		st = a.upd
		a.mu.Unlock()
	}
	st.Current = version.Version
	st.Available = update.Newer(version.Version, st.Latest)
	st.Possible = update.Possible()
	return st
}

// StartUpdate implements core.Host.
func (a *App) StartUpdate(source string) error {
	a.mu.Lock()
	tag := a.upd.Latest
	busy := a.upd.State != ""
	a.mu.Unlock()
	switch {
	case busy:
		return i18n.Err("err.update_busy")
	case !update.Possible():
		return i18n.Err("err.update_manual")
	case !update.Newer(version.Version, tag):
		return i18n.Err("err.update_none")
	case a.tasks.Count() > 0:
		return i18n.Err("err.update_tasks")
	}
	set := func(state, err string) {
		a.mu.Lock()
		a.upd.State, a.upd.Error = state, err
		a.mu.Unlock()
	}
	set("downloading", "")
	a.auditLog.Add(audit.Entry{Source: source, Action: "update", Detail: version.Version + " → " + tag, OK: true})
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
		defer cancel()
		stage, err := update.Fetch(ctx, tag)
		if err == nil {
			set("installing", "")
			err = update.Begin(ctx, stage, version.Version, tag)
		}
		if err != nil {
			a.log.Warn("update failed", "err", err)
			a.auditLog.Add(audit.Entry{Source: audit.SourceSystem, Action: "update", Detail: err.Error(), OK: false})
			set("", i18n.Message(a.Lang(), err))
			return
		}
		// The helper restarts this service. Should it die instead, the page
		// must not say "installing" for ever.
		select {
		case <-a.ctx.Done():
		case <-time.After(5 * time.Minute):
			set("", "timeout")
		}
	}()
	return nil
}

func (a *App) updateResult(raw json.RawMessage) error {
	var r UpdateResult
	if err := json.Unmarshal(raw, &r); err != nil || r.To == "" {
		return errors.New("invalid arguments")
	}
	a.auditLog.Add(audit.Entry{Source: audit.SourceSystem, Action: "update", Detail: r.To + " " + r.Error, OK: r.Error == ""})
	if r.Error == "" {
		a.tell(i18n.T(a.Lang(), "update.done", htmlEsc(r.To)), "health")
	} else {
		a.tell(i18n.T(a.Lang(), "update.failed", htmlEsc(r.To), htmlEsc(version.Version), htmlEsc(r.Error)), "health")
	}
	return nil
}
