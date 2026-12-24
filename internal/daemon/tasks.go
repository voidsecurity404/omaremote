package daemon

import (
	"fmt"
	"strings"
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/core"
	"omaremote/internal/i18n"
	"omaremote/internal/tasks"
)

// tell sends a message that must not get lost: when the bot is offline or the
// network is down it is tried again for a while. The button opens tab.
func (a *App) tell(text, tab string) {
	go func() {
		started := time.Now()
		for time.Since(started) < 30*time.Minute {
			// After a restart the link takes a while, minutes on a bad day;
			// without it the message would have no button.
			linked := a.tun.State().State != core.TunnelStarting || time.Since(started) > 4*time.Minute
			if n := a.Notifier(); n != nil && linked {
				err := n.SendPanel(text, tab)
				if err == nil {
					return
				}
				a.log.Warn("message not sent; trying again", "err", err)
			}
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()
}

const noticeOutput = 1500

// taskNotice is the chat message for a run that ended.
func (a *App) taskNotice(r tasks.Run) string {
	key := "task." + r.State
	if r.Kind == tasks.Process {
		key = "task.process"
	}
	text := i18n.T(a.Lang(), key, htmlEsc(r.Name))
	if !r.Started.IsZero() && !r.Ended.IsZero() && r.State != tasks.Lost {
		text += " · " + r.Ended.Sub(r.Started).Round(time.Second).String()
	}
	if r.State == tasks.Failed && r.Exit > 0 {
		text += fmt.Sprintf(" · exit %d", r.Exit)
	}
	out := []rune(strings.TrimSpace(r.Output))
	if len(out) == 0 {
		return text
	}
	if r.Kind == tasks.Claude {
		if len(out) > noticeOutput {
			out = append(out[:noticeOutput:noticeOutput], '…')
		}
		return text + "\n\n" + htmlEsc(string(out))
	}
	if len(out) > noticeOutput {
		out = append([]rune("…"), out[len(out)-noticeOutput:]...)
	}
	return text + "\n<pre>" + htmlEsc(string(out)) + "</pre>"
}

func (a *App) taskEnv() tasks.Env {
	return tasks.Env{
		Shell:     func() string { return a.store.Get().Shell.ExecShell },
		ClaudeDir: func() string { return a.store.Get().Claude.WorkDir() },
		ClaudeCmd: func() string {
			if c := a.store.Get().Claude.Command; c != "" {
				return c
			}
			return "claude"
		},
		Active: func() bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.enabled
		},
		Changed: a.Changed,
		// A minute's notice, so that it can be called off.
		Power: func(action string) error {
			_, err := a.pwr.Schedule(action, time.Minute)
			if err == nil {
				a.tell(i18n.T(a.Lang(), "task.power", i18n.T(a.Lang(), "power."+action)), "power")
			}
			return err
		},
		Finished: func(r tasks.Run) {
			var err error
			if r.State == tasks.Failed {
				err = fmt.Errorf("exit %d", r.Exit)
			}
			a.auditLog.Add(audit.Entry{Source: audit.SourceSystem, Action: "task." + r.State, Detail: r.Name, OK: err == nil})
			if r.Notify {
				a.tell(a.taskNotice(r), "tasks")
			}
		},
		Missed: func(p tasks.Plan, at time.Time) {
			a.auditLog.Add(audit.Entry{Source: audit.SourceSystem, Action: "task.missed", Detail: p.Name, OK: false})
			a.tell(i18n.T(a.Lang(), "task.missed", htmlEsc(p.Name), at.Local().Format("02.01 15:04")), "tasks")
		},
	}
}

// Tasks implements core.Host.
func (a *App) Tasks() *tasks.Manager { return a.tasks }
