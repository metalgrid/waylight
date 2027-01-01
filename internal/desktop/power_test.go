package desktop

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type recordedPowerCall struct {
	method      string
	interactive bool
}

type fakeLogin struct {
	answers map[string]string
	calls   chan recordedPowerCall
	block   chan struct{}
}

func (f *fakeLogin) answer(method string) (string, *dbus.Error) {
	answer := f.answers[method]
	if answer == "error" {
		return "", dbus.NewError(
			"org.freedesktop.DBus.Error.Failed", []any{"private test failure"},
		)
	}
	return answer, nil
}

func (f *fakeLogin) CanSuspend() (string, *dbus.Error) {
	return f.answer("CanSuspend")
}

func (f *fakeLogin) CanReboot() (string, *dbus.Error) {
	return f.answer("CanReboot")
}

func (f *fakeLogin) CanPowerOff() (string, *dbus.Error) {
	return f.answer("CanPowerOff")
}

func (f *fakeLogin) perform(method string, interactive bool) *dbus.Error {
	_, err := f.answer(method)
	f.calls <- recordedPowerCall{method: method, interactive: interactive}
	if f.block != nil && method == "Suspend" {
		<-f.block
	}
	return err
}

func (f *fakeLogin) Suspend(interactive bool) *dbus.Error {
	return f.perform("Suspend", interactive)
}

func (f *fakeLogin) Reboot(interactive bool) *dbus.Error {
	return f.perform("Reboot", interactive)
}

func (f *fakeLogin) PowerOff(interactive bool) *dbus.Error {
	return f.perform("PowerOff", interactive)
}

func startFakeLogin(t *testing.T, address string, answers map[string]string) *fakeLogin {
	t.Helper()
	conn := connectPrivate(t, address)
	fake := &fakeLogin{answers: answers, calls: make(chan recordedPowerCall, 16)}
	exportPrivate(t, conn, fake, loginPath, loginInterface)
	ownPrivateName(t, conn, loginDestination)
	return fake
}

func waitPowerCall(t *testing.T, fake *fakeLogin, method string) {
	t.Helper()
	select {
	case call := <-fake.calls:
		if call.method != method {
			t.Fatalf("power method = %q, want %q", call.method, method)
		}
		if call.interactive {
			t.Fatalf("%s allowed interactive authorization", method)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for fake power method %s", method)
	}
}

func expectNoPowerCall(t *testing.T, fake *fakeLogin) {
	t.Helper()
	select {
	case call := <-fake.calls:
		t.Fatalf("unexpected power call: %+v", call)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestPowerPrivateBusCapabilitiesAndActions(t *testing.T) {
	address := startPrivateBus(t)
	if got := Capabilities(t.Context()); got != 0 {
		t.Fatalf("capabilities without logind = %d, want 0", got)
	}
	if err := Power(t.Context(), 0); err == nil {
		t.Fatal("power action without logind succeeded")
	}

	fake := startFakeLogin(t, address, map[string]string{
		"CanSuspend":  "yes",
		"CanReboot":   "error",
		"CanPowerOff": "yes",
		"Suspend":     "ok",
		"Reboot":      "error",
		"PowerOff":    "ok",
	})
	if got := Capabilities(t.Context()); got != 5 {
		t.Fatalf("capabilities = %d, want 5 (suspend and power off)", got)
	}

	if err := Power(t.Context(), 0); err != nil {
		t.Fatalf("Suspend failed: %v", err)
	}
	waitPowerCall(t, fake, "Suspend")
	if err := Power(t.Context(), 1); err == nil ||
		!strings.Contains(err.Error(), "no fallback was attempted") {
		t.Fatalf("Reboot error = %v, want no-fallback failure", err)
	}
	waitPowerCall(t, fake, "Reboot")
	if err := Power(t.Context(), 2); err != nil {
		t.Fatalf("PowerOff failed: %v", err)
	}
	waitPowerCall(t, fake, "PowerOff")

	for _, index := range []int{-1, 3} {
		if err := Power(t.Context(), index); err == nil ||
			!strings.Contains(err.Error(), "unsupported power action") {
			t.Fatalf("Power(%d) error = %v, want unsupported action", index, err)
		}
	}
	expectNoPowerCall(t, fake)
}

func TestCapabilitiesRequiresExactYes(t *testing.T) {
	address := startPrivateBus(t)
	_ = startFakeLogin(t, address, map[string]string{
		"CanSuspend":  "yes",
		"CanReboot":   "YES",
		"CanPowerOff": "no",
	})
	if got := Capabilities(t.Context()); got != 1 {
		t.Fatalf("capabilities = %d, want only suspend bit 1", got)
	}
}

func TestPowerTimeoutReportsUnknownOutcome(t *testing.T) {
	address := startPrivateBus(t)
	conn := connectPrivate(t, address)
	fake := &fakeLogin{
		answers: map[string]string{"Suspend": "ok"},
		calls:   make(chan recordedPowerCall, 16),
		block:   make(chan struct{}),
	}
	exportPrivate(t, conn, fake, loginPath, loginInterface)
	ownPrivateName(t, conn, loginDestination)
	var unblockOnce sync.Once
	unblock := func() { unblockOnce.Do(func() { close(fake.block) }) }
	t.Cleanup(unblock)

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := Power(ctx, 0)
	if err == nil || !strings.Contains(err.Error(), "timed out") ||
		!strings.Contains(err.Error(), "outcome is unknown") {
		t.Fatalf("Power timeout error = %v, want unknown outcome", err)
	}
	waitPowerCall(t, fake, "Suspend")
	unblock()
}

type slowCapabilityLogin struct {
	*fakeLogin
	started chan struct{}
	release chan struct{}
}

func (f *slowCapabilityLogin) CanPowerOff() (string, *dbus.Error) {
	close(f.started)
	<-f.release
	return "yes", nil
}

func TestCapabilitiesTimeoutDiscardsPartialResults(t *testing.T) {
	address := startPrivateBus(t)
	conn := connectPrivate(t, address)
	fake := &slowCapabilityLogin{
		fakeLogin: &fakeLogin{
			answers: map[string]string{"CanSuspend": "yes", "CanReboot": "yes"},
			calls:   make(chan recordedPowerCall, 1),
		},
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	exportPrivate(t, conn, fake, loginPath, loginInterface)
	ownPrivateName(t, conn, loginDestination)
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(fake.release) }) }
	t.Cleanup(unblock)

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	results := make(chan uint32, 1)
	go func() { results <- Capabilities(ctx) }()
	select {
	case <-fake.started:
	case got := <-results:
		t.Fatalf("Capabilities returned %d before the slow query", got)
	case <-time.After(5 * time.Second):
		t.Fatal("Capabilities did not reach the slow query")
	}
	select {
	case got := <-results:
		if got != 0 {
			t.Fatalf("Capabilities returned partial mask %d after timeout, want 0", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Capabilities did not return after its context deadline")
	}
	unblock()
}
