package media

import (
	"bufio"
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type hungPlayer struct{ stop chan struct{} }

func (h hungPlayer) Get(iface, prop string) (dbus.Variant, *dbus.Error) {
	<-h.stop
	return dbus.MakeVariant(""), nil
}

// A frozen player (it owns its name but never answers) must not freeze the
// media page or the bot. Runs on a private bus.
func TestHungPlayerDoesNotBlock(t *testing.T) {
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	cmd := exec.Command(bin, "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", strings.TrimSpace(addr))

	conn, err := sessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	h := hungPlayer{make(chan struct{})}
	defer close(h.stop)
	if err := conn.Export(h, "/org/mpris/MediaPlayer2", "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.RequestName("org.mpris.MediaPlayer2.frozen", 0); err != nil {
		t.Fatal(err)
	}
	done := make(chan []Player, 1)
	go func() { ps, _ := Players(context.Background()); done <- ps }()
	select {
	case ps := <-done:
		if len(ps) != 1 || ps[0].Name != "frozen" {
			t.Fatalf("players = %+v", ps)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("a frozen player blocked the player list")
	}
}
