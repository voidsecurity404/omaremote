// Command omaremote is the Omaremote daemon and its command-line client.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"omaremote/internal/audit"
	"omaremote/internal/control"
	"omaremote/internal/core"
	"omaremote/internal/daemon"
	"omaremote/internal/version"
)

const usage = `Omaremote — control this Omarchy computer from Telegram.

Usage:
  omaremote daemon                 run the service (systemd starts this)
  omaremote status [--json]        show the current state
  omaremote watch                  stream status as JSON lines (bar widget)
  omaremote enable | disable | toggle
  omaremote set-token              read the bot token from stdin
  omaremote set-admin <id>         your numeric Telegram user id
  omaremote set <key> <value>      language ru|en, autostart true|false,
                                   tunnel_provider cloudflared|manual|none,
                                   public_url https://…, listen_addr host:port,
                                   notify_local_sessions, notify_local_capture,
                                   chat_shell, alerts_online, alerts_unauthorized
  omaremote test                   send a test message to the admin
  omaremote pin set | clear        set (PIN read from stdin) or remove the PIN
  omaremote biometric reset        forget the WebApp biometric key
  omaremote revoke                 end all WebApp sessions and terminals
  omaremote cancel                 cancel a scheduled shutdown/reboot
  omaremote panic                  emergency stop (turns autostart off)
  omaremote audit [-n 20] [--json] recent activity
  omaremote reload                 re-read config.json after editing it
  omaremote restart-tunnel         get a fresh tunnel
  omaremote doctor                 check what remote control depends on
  omaremote version

Add --json to any client command for machine-readable output.
`

func main() {
	args := os.Args[1:]
	jsonOut := false
	var rest []string
	for _, a := range args {
		if a == "--json" {
			jsonOut = true
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) == 0 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, params := rest[0], rest[1:]
	switch cmd {
	case "daemon":
		os.Exit(runDaemon())
	case "version", "--version", "-v":
		fmt.Println("omaremote", version.String())
		return
	case "help", "--help", "-h":
		fmt.Print(usage)
		return
	case "watch":
		os.Exit(runWatch())
	case "apply-update": // run by the daemon, see internal/update
		os.Exit(runApplyUpdate(params))
	case "claude-event": // run by Claude Code's hooks, see internal/daemon
		runClaudeEvent()
		return
	}
	data, err := runClient(cmd, params)
	if jsonOut {
		out := map[string]any{"ok": err == nil}
		if err != nil {
			out["error"] = err.Error()
		}
		if data != nil {
			out["data"] = data
		}
		_ = json.NewEncoder(os.Stdout).Encode(out)
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "omaremote:", err)
		os.Exit(1)
	}
	printHuman(cmd, data)
}

func runDaemon() int {
	level := slog.LevelInfo
	if os.Getenv("OMAREMOTE_LOG") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	app, err := daemon.New(log)
	if err != nil {
		log.Error("startup failed", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx); err != nil {
		log.Error("daemon failed", "err", err)
		return 1
	}
	return 0
}

func runWatch() int {
	for {
		c, err := control.Dial()
		if err == nil {
			err = c.Watch(func(line []byte) error {
				_, werr := os.Stdout.Write(line)
				return werr
			})
			c.Close()
			if errors.Is(err, syscall.EPIPE) {
				return 0
			}
		}
		// Tell the widget the daemon is gone, then retry.
		fmt.Println(`{"event":"offline"}`)
		time.Sleep(3 * time.Second)
	}
}

func readSecret(prompt string) (string, error) {
	if st, _ := os.Stdin.Stat(); st.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprint(os.Stderr, prompt)
		// Hide typing on a terminal.
		_ = exec("stty", "-echo")
		defer func() { _ = exec("stty", "echo"); fmt.Fprintln(os.Stderr) }()
	}
	r := bufio.NewReader(io.LimitReader(os.Stdin, 4096))
	line, err := r.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func exec(name string, args ...string) error {
	p, err := os.StartProcess("/usr/bin/"+name, append([]string{name}, args...), &os.ProcAttr{Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
	if err != nil {
		return err
	}
	_, err = p.Wait()
	return err
}

func runClient(cmd string, params []string) (any, error) {
	call := func(name string, args any, timeout time.Duration) (any, error) {
		c, err := control.Dial()
		if err != nil {
			return nil, err
		}
		defer c.Close()
		var out json.RawMessage
		if err := c.Call(name, args, &out, timeout); err != nil {
			return nil, err
		}
		if len(out) == 0 {
			return nil, nil
		}
		var v any
		_ = json.Unmarshal(out, &v)
		return v, nil
	}
	short := 15 * time.Second
	switch cmd {
	case "status":
		return call("status", nil, short)
	case "enable", "disable", "toggle", "panic", "reload":
		return call(cmd, nil, 30*time.Second)
	case "restart-tunnel":
		return call("restart_tunnel", nil, 30*time.Second)
	case "cancel":
		return call("power_cancel", nil, short)
	case "doctor":
		return call("health", nil, 30*time.Second)
	case "revoke":
		return call("revoke_sessions", nil, short)
	case "test":
		return call("test", nil, 30*time.Second)
	case "config":
		return call("config", nil, short)
	case "set-token":
		tok, err := readSecret("Bot token: ")
		if err != nil {
			return nil, err
		}
		return call("set_token", map[string]string{"token": tok}, 30*time.Second)
	case "set-admin":
		if len(params) != 1 {
			return nil, errors.New("usage: omaremote set-admin <telegram-id>")
		}
		return call("set_admin", map[string]json.Number{"admin_id": json.Number(params[0])}, short)
	case "set":
		if len(params) != 2 {
			return nil, errors.New("usage: omaremote set <key> <value>")
		}
		var value any = params[1]
		if b, err := strconv.ParseBool(params[1]); err == nil && params[1] != "1" && params[1] != "0" {
			value = b
		}
		return call("set", map[string]any{"key": params[0], "value": value}, 30*time.Second)
	case "pin":
		if len(params) != 1 {
			return nil, errors.New("usage: omaremote pin set|clear")
		}
		switch params[0] {
		case "set":
			pin, err := readSecret("New PIN (4–12 digits): ")
			if err != nil {
				return nil, err
			}
			return call("pin_set", map[string]string{"pin": pin}, short)
		case "clear":
			return call("pin_clear", nil, short)
		}
		return nil, errors.New("usage: omaremote pin set|clear")
	case "biometric":
		if len(params) != 1 || params[0] != "reset" {
			return nil, errors.New("usage: omaremote biometric reset")
		}
		return call("biometric_reset", nil, short)
	case "audit":
		n := 20
		for i := 0; i < len(params); i++ {
			if params[i] == "-n" && i+1 < len(params) {
				n, _ = strconv.Atoi(params[i+1])
				i++
			}
		}
		return call("audit", map[string]int{"limit": n}, short)
	}
	return nil, fmt.Errorf("unknown command %q (see: omaremote help)", cmd)
}

func printHuman(cmd string, data any) {
	b, _ := json.Marshal(data)
	switch cmd {
	case "status", "enable", "disable", "toggle", "reload", "restart-tunnel", "set", "set-admin", "panic":
		var st core.Status
		if json.Unmarshal(b, &st) == nil && st.Version != "" {
			printStatus(st)
			return
		}
	case "audit":
		var es []audit.Entry
		if json.Unmarshal(b, &es) == nil {
			for i := len(es) - 1; i >= 0; i-- {
				e := es[i]
				mark := "ok "
				if !e.OK {
					mark = "ERR"
				}
				fmt.Printf("%s  %s  %-7s %-22s %s\n", e.Time.Local().Format("2006-01-02 15:04:05"), mark, e.Source, e.Action, e.Detail)
			}
			return
		}
	case "doctor":
		var cs []core.Check
		if json.Unmarshal(b, &cs) == nil {
			for _, c := range cs {
				fmt.Printf("%-5s %-10s %s\n", c.Level, c.ID, c.Detail)
			}
			return
		}
	case "set-token", "test":
		var m map[string]string
		if json.Unmarshal(b, &m) == nil && m["username"] != "" {
			fmt.Printf("OK: @%s\n", m["username"])
			return
		}
	}
	if data == nil {
		fmt.Println("OK")
		return
	}
	out, _ := json.MarshalIndent(data, "", "  ")
	fmt.Println(string(out))
}

func printStatus(st core.Status) {
	onoff := map[bool]string{true: "on", false: "off"}
	fmt.Printf("Omaremote %s\n", st.Version)
	fmt.Printf("  enabled:    %s (autostart %s)\n", onoff[st.Enabled], onoff[st.Autostart])
	if !st.Configured {
		fmt.Println("  setup:      bot token and admin id are required (omaremote set-token / set-admin)")
	}
	bot := st.BotState
	if st.BotUsername != "" {
		bot += " @" + st.BotUsername
	}
	if st.BotError != "" {
		bot += " — " + st.BotError
	}
	fmt.Printf("  bot:        %s\n", bot)
	admin, token := "not set", "not set"
	if st.AdminID != 0 {
		admin = strconv.FormatInt(st.AdminID, 10)
	}
	if st.TokenMasked != "" {
		token = st.TokenMasked
	}
	fmt.Printf("  admin:      %s   token: %s\n", admin, token)
	tun := st.TunnelState + " (" + st.TunnelProv + ")"
	if st.TunnelError != "" {
		tun += " — " + st.TunnelError
	}
	fmt.Printf("  tunnel:     %s\n", tun)
	if st.WebAppURL != "" {
		fmt.Printf("  webapp:     %s\n", st.WebAppURL)
	}
	fmt.Printf("  sessions:   %d webapp, %d terminals (%d viewing), %d live screens, %d jobs\n", st.Sessions, st.Terminals, st.Viewers, st.LiveScreens, st.Jobs)
	fmt.Printf("  security:   PIN %s, biometrics %s\n", onoff[st.PinSet], onoff[st.BiometricSet])
	if st.PendingPower != nil {
		fmt.Printf("  scheduled:  %s at %s\n", st.PendingPower.Action, st.PendingPower.At.Local().Format("15:04"))
	}
	if len(st.Warnings) > 0 {
		fmt.Printf("  warnings:   %s\n", strings.Join(st.Warnings, ", "))
	}
}
