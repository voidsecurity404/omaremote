package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"omaremote/internal/control"
	"omaremote/internal/core"
	"omaremote/internal/daemon"
	"omaremote/internal/update"
)

func daemonStatus() (st core.Status, err error) {
	c, err := control.Dial()
	if err != nil {
		return st, err
	}
	defer c.Close()
	return st, c.Call("status", nil, &st, 5*time.Second)
}

// runApplyUpdate carries out an update started from the panel. It is the new
// release's own program, run outside the service.
func runApplyUpdate(args []string) int {
	if len(args) != 3 {
		return 2
	}
	stage, from, to := args[0], args[1], args[2]
	wait := 2 * time.Minute
	if d, err := time.ParseDuration(os.Getenv("OMAREMOTE_UPDATE_WAIT")); err == nil {
		wait = d
	}
	before, _ := daemonStatus()
	online := before.BotState == core.BotOnline
	until := func(version string, wait time.Duration) error {
		err := errors.New("it did not start")
		for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(time.Second) {
			st, derr := daemonStatus()
			switch {
			case derr != nil:
				err = errors.New("it did not start")
			case !strings.HasPrefix(st.Version, version):
				err = fmt.Errorf("%s is still running", st.Version)
			case online && st.BotState != core.BotOnline:
				err = errors.New("its bot did not come online " + st.BotError)
			default:
				return nil
			}
		}
		return err
	}
	res := daemon.UpdateResult{From: from, To: to}
	if err := update.Apply(stage, func() error { return until(to, wait) }); err != nil {
		res.Error = strings.TrimSpace(err.Error())
		online = false
		_ = until("", 30*time.Second)
	}
	fmt.Println("update", from, "to", to, "error:", res.Error)
	c, err := control.Dial()
	if err != nil {
		return 1
	}
	defer c.Close()
	if err := c.Call("update_result", res, nil, 15*time.Second); err != nil || res.Error != "" {
		return 1
	}
	return 0
}
