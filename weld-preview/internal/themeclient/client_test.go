package themeclient

import (
	"bufio"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/godbus/dbus/v5"
)

type fakeService struct {
	mu         sync.Mutex
	deny       bool
	authorized dbus.Sender
	installed  bool
}

func (s *fakeService) AuthorizeInstall(sender dbus.Sender, name string) (string, *dbus.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deny {
		return "", dbus.NewError("org.waylight.Denied", nil)
	}
	s.authorized = sender
	return "ticket", nil
}
func (s *fakeService) Install(sender dbus.Sender, name, ticket string, files map[string][]byte) *dbus.Error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sender != s.authorized || name != "test" || ticket != "ticket" || string(files["base.css"]) != "content" {
		return dbus.NewError("org.waylight.Invalid", nil)
	}
	s.installed = true
	return nil
}
func (s *fakeService) Apply(name, palette string) *dbus.Error { return nil }

func privateService(t *testing.T, fake *fakeService) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "dbus-daemon", "--session", "--print-address=1", "--nofork")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	address, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address = strings.TrimSpace(address)
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", address)
	conn, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.Export(fake, path, iface); err != nil {
		t.Fatal(err)
	}
	reply, err := conn.RequestName(service, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("request name: %v %v", reply, err)
	}
}
func TestInstallAuthorizationPrecedesDownload(t *testing.T) {
	fake := &fakeService{}
	privateService(t, fake)
	called := false
	err := Install(t.Context(), "test", func(ctx context.Context) (map[string][]byte, error) {
		called = true
		return map[string][]byte{"base.css": []byte("content")}, nil
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if err != nil || !called || !fake.installed {
		t.Fatalf("err=%v called=%v installed=%v", err, called, fake.installed)
	}
}
func TestDownloadFailureDoesNotInstall(t *testing.T) {
	fake := &fakeService{}
	privateService(t, fake)
	want := errors.New("download failed")
	err := Install(t.Context(), "test", func(context.Context) (map[string][]byte, error) {
		return nil, want
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if !errors.Is(err, want) || fake.installed {
		t.Fatalf("err=%v installed=%v", err, fake.installed)
	}
}

func TestDeniedDoesNotDownload(t *testing.T) {
	fake := &fakeService{deny: true}
	privateService(t, fake)
	called := false
	err := Install(t.Context(), "test", func(context.Context) (map[string][]byte, error) {
		called = true
		return nil, errors.New("must not download")
	})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if err == nil || called || fake.installed {
		t.Fatalf("err=%v called=%v installed=%v", err, called, fake.installed)
	}
}
