package desktop

import (
	"bufio"
	"bytes"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// startPrivateBus starts a disposable bus and points the public desktop API
// at it. No test uses the host's default system bus.
func startPrivateBus(t *testing.T) string {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(), "dbus-daemon", "--session", "--print-address=1", "--nofork",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("private bus stdout: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start private dbus-daemon: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() && stderr.Len() != 0 {
			t.Logf("private dbus-daemon: %s", stderr.String())
		}
	})

	type readResult struct {
		address string
		err     error
	}
	addresses := make(chan readResult, 1)
	go func() {
		address, err := bufio.NewReader(stdout).ReadString('\n')
		addresses <- readResult{address: address, err: err}
	}()
	select {
	case result := <-addresses:
		if result.err != nil {
			t.Fatalf("read private bus address: %v", result.err)
		}
		address := strings.TrimSpace(result.address)
		if address == "" {
			t.Fatal("private dbus-daemon returned an empty address")
		}
		t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", address)
		return address
	case <-time.After(5 * time.Second):
		t.Fatal("timed out starting private dbus-daemon")
		return ""
	}
}

func connectPrivate(t *testing.T, address string) *dbus.Conn {
	t.Helper()
	conn, err := dbus.Connect(address)
	if err != nil {
		t.Fatalf("connect to private bus: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func ownPrivateName(t *testing.T, conn *dbus.Conn, name string) {
	t.Helper()
	reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue)
	if err != nil {
		t.Fatalf("own private D-Bus name %s: %v", name, err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("own private D-Bus name %s: reply %v", name, reply)
	}
}

func exportPrivate(t *testing.T, conn *dbus.Conn, value any, path dbus.ObjectPath, iface string) {
	t.Helper()
	if err := conn.Export(value, path, iface); err != nil {
		t.Fatalf("export private D-Bus object: %v", err)
	}
}

func emitPrivate(t *testing.T, conn *dbus.Conn, path dbus.ObjectPath, name string, body ...any) {
	t.Helper()
	if err := conn.Emit(path, name, body...); err != nil {
		t.Fatalf("emit private D-Bus signal %s: %v", name, err)
	}
}
