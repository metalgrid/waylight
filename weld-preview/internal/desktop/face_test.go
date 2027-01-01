package desktop

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type faceResponse struct {
	id       string
	approved bool
}

type fakeZDR struct {
	enrolled  map[string]bool
	responses chan faceResponse
}

func (f *fakeZDR) ServerInfo() (string, bool, *dbus.Error) {
	return "private-test", true, nil
}

func (f *fakeZDR) HasTemplates(username string) (bool, *dbus.Error) {
	return f.enrolled[username], nil
}

func (f *fakeZDR) RegisterAgent() *dbus.Error {
	return nil
}

func (f *fakeZDR) Respond(id string, approved bool) *dbus.Error {
	f.responses <- faceResponse{id: id, approved: approved}
	return nil
}

func startFakeZDR(t *testing.T, address string, enrolled map[string]bool) (*dbus.Conn, *fakeZDR) {
	t.Helper()
	conn := connectPrivate(t, address)
	fake := &fakeZDR{enrolled: enrolled, responses: make(chan faceResponse, 128)}
	exportPrivate(t, conn, fake, zdrPath, zdrInterface)
	ownPrivateName(t, conn, zdrDestination)
	return conn, fake
}

func testFace(t *testing.T) *Face {
	t.Helper()
	passwd := filepath.Join(t.TempDir(), "passwd")
	contents := "root:x:0:0::/root:/bin/false\n" +
		"greeter:x:961:961::/:/usr/bin/nologin\n" +
		"alice:x:1000:1000::/home/alice:/bin/false\n"
	if err := os.WriteFile(passwd, []byte(contents), 0o600); err != nil {
		t.Fatalf("write test passwd: %v", err)
	}
	face := NewFace()
	face.passwdPath = passwd
	face.euid = 961
	return face
}

func waitFaceEvent(t *testing.T, events <-chan FaceEvent) FaceEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for face event")
		return FaceEvent{}
	}
}

func expectFaceEvent(t *testing.T, events <-chan FaceEvent, want FaceEvent) {
	t.Helper()
	got := waitFaceEvent(t, events)
	if got.Available != want.Available ||
		!slices.Equal(got.Users, want.Users) ||
		got.Feedback != want.Feedback {
		t.Fatalf("face event = %+v, want %+v", got, want)
	}
}

func expectNoFaceEvent(t *testing.T, events <-chan FaceEvent) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected face event: %+v", event)
	case <-time.After(150 * time.Millisecond):
	}
}

func waitFaceResponse(t *testing.T, fake *fakeZDR, id string, approved bool) {
	t.Helper()
	select {
	case response := <-fake.responses:
		if response.id != id || response.approved != approved {
			t.Fatalf("consent response = %+v, want id %q approved %v", response, id, approved)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for consent response %q", id)
	}
}

func expectNoFaceResponse(t *testing.T, fake *fakeZDR) {
	t.Helper()
	select {
	case response := <-fake.responses:
		t.Fatalf("unexpected consent response: %+v", response)
	case <-time.After(150 * time.Millisecond):
	}
}

func requestFaceConsent(t *testing.T, conn *dbus.Conn, id, username, service string) {
	t.Helper()
	emitPrivate(
		t, conn, zdrPath, zdrInterface+".AuthRequested",
		id, username, service, "", "",
	)
}

func sendFaceFeedback(t *testing.T, conn *dbus.Conn, id, kind string) {
	t.Helper()
	emitPrivate(t, conn, zdrPath, zdrInterface+".AuthFeedback", id, kind, "daemon detail")
}

func TestFacePrivateBusConsentAndCompleteEvents(t *testing.T) {
	address := startPrivateBus(t)
	service, fake := startFakeZDR(t, address, map[string]bool{
		"alice": true, "bob": true, "charlie": true,
	})
	rogue := connectPrivate(t, address)
	face := testFace(t)
	events := make(chan FaceEvent, 64)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		face.Run(ctx, func(event FaceEvent) { events <- event })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("face Run did not stop")
		}
	})

	expectFaceEvent(t, events, FaceEvent{Available: true, Users: []string{}})
	face.Check("alice")
	expectFaceEvent(t, events, FaceEvent{Available: true, Users: []string{"alice"}})
	// A duplicate check is silent; the next event must be Bob's new state.
	face.Check("alice")
	face.Check("bob")
	expectFaceEvent(t, events, FaceEvent{Available: true, Users: []string{"alice", "bob"}})

	face.Arm("alice")
	requestFaceConsent(t, service, "id-1", "alice", greetdService)
	waitFaceResponse(t, fake, "id-1", true)
	// The same arm cannot approve a second request.
	requestFaceConsent(t, service, "id-2", "alice", greetdService)
	waitFaceResponse(t, fake, "id-2", false)

	sendFaceFeedback(t, service, "id-1", "capturing")
	expectFaceEvent(t, events, FaceEvent{
		Available: true,
		Users:     []string{"alice", "bob"},
		Feedback:  "Look at the camera…",
	})
	// The same interface, path, and body from another sender are not zdr.
	sendFaceFeedback(t, rogue, "id-1", "matched")
	expectNoFaceEvent(t, events)
	sendFaceFeedback(t, service, "id-1", "no-face")
	expectFaceEvent(t, events, FaceEvent{
		Available: true,
		Users:     []string{"alice", "bob"},
		Feedback:  "No face in view…",
	})
	sendFaceFeedback(t, service, "id-1", "matched")
	expectFaceEvent(t, events, FaceEvent{
		Available: true,
		Users:     []string{"alice", "bob"},
		Feedback:  "Face matched.",
	})
	sendFaceFeedback(t, service, "id-1", "capturing")
	expectNoFaceEvent(t, events)
	face.Check("charlie")
	expectFaceEvent(t, events, FaceEvent{
		Available: true,
		Users:     []string{"alice", "bob", "charlie"},
	})

	// Non-greetd requests are ignored and do not consume the greeter arm.
	face.Arm("alice")
	requestFaceConsent(t, service, "wrong-service", "alice", "sudo")
	requestFaceConsent(t, service, "right-service", "alice", greetdService)
	waitFaceResponse(t, fake, "right-service", true)

	face.Arm("bob")
	face.Disarm()
	requestFaceConsent(t, service, "disarmed", "bob", greetdService)
	waitFaceResponse(t, fake, "disarmed", false)

	// A rogue request neither answers nor consumes the real user's arm.
	face.Arm("alice")
	requestFaceConsent(t, rogue, "spoofed", "alice", greetdService)
	expectNoFaceResponse(t, fake)
	requestFaceConsent(t, service, "genuine", "alice", greetdService)
	waitFaceResponse(t, fake, "genuine", true)

	// Unknown kinds and feedback after Disarm stay silent.
	sendFaceFeedback(t, service, "genuine", "bogus")
	sendFaceFeedback(t, service, "genuine", "capturing")
	expectFaceEvent(t, events, FaceEvent{
		Available: true,
		Users:     []string{"alice", "bob", "charlie"},
		Feedback:  "Look at the camera…",
	})
	face.Disarm()
	sendFaceFeedback(t, service, "genuine", "matched")
	expectNoFaceEvent(t, events)

	cancel()
	expectFaceEvent(t, events, FaceEvent{
		Available: false,
		Users:     []string{"alice", "bob", "charlie"},
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("face Run did not return after cancellation")
	}
}

func TestFaceUnavailableFailsClosed(t *testing.T) {
	startPrivateBus(t) // No zdr service owns the name on this private bus.
	face := NewFace()
	events := make(chan FaceEvent, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		face.Run(ctx, func(event FaceEvent) { events <- event })
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("unavailable face Run did not return")
	}
	expectFaceEvent(t, events, FaceEvent{Available: false, Users: []string{}})
	face.Arm("alice")
	if face.decide("request", "alice", greetdService) {
		t.Fatal("unavailable face agent approved consent")
	}
}

func TestFaceReturnsWhenPinnedOwnerDisappears(t *testing.T) {
	address := startPrivateBus(t)
	service, _ := startFakeZDR(t, address, map[string]bool{})
	face := testFace(t)
	events := make(chan FaceEvent, 2)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		face.Run(ctx, func(event FaceEvent) { events <- event })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("face Run did not stop")
		}
	})

	expectFaceEvent(t, events, FaceEvent{Available: true, Users: []string{}})
	_ = service.Close()
	expectFaceEvent(t, events, FaceEvent{Available: false, Users: []string{}})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("face Run did not return when its owner disappeared")
	}
}

func TestFaceControlsAreNonblockingAndRaceSafe(t *testing.T) {
	address := startPrivateBus(t)
	_, _ = startFakeZDR(t, address, map[string]bool{"alice": true})
	face := testFace(t)
	events := make(chan FaceEvent, 128)
	started := make(chan struct{})
	release := make(chan struct{})
	var initial sync.Once
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		face.Run(ctx, func(event FaceEvent) {
			events <- event
			initial.Do(func() {
				close(started)
				<-release
			})
		})
	}()
	t.Cleanup(func() {
		cancel()
		unblock()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("face Run did not stop")
		}
	})

	expectFaceEvent(t, events, FaceEvent{Available: true, Users: []string{}})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("face callback did not start")
	}
	methodsDone := make(chan struct{})
	go func() {
		defer close(methodsDone)
		face.Arm("alice")
		face.Check("alice")
		face.Disarm()
	}()
	select {
	case <-methodsDone:
	case <-time.After(2 * time.Second):
		t.Fatal("face controls blocked behind the event callback")
	}
	unblock()
	expectFaceEvent(t, events, FaceEvent{Available: true, Users: []string{"alice"}})

	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for range 200 {
				face.Arm("alice")
				face.Check("alice")
				face.Disarm()
			}
		})
	}
	workers.Wait()
	cancel()
	expectFaceEvent(t, events, FaceEvent{Available: false, Users: []string{"alice"}})
}

func TestUsernameForUIDMatchesOnlyTheUIDField(t *testing.T) {
	passwd := "root:x:0:0::/root:/bin/false\n" +
		"broken line\n" +
		"greeter:x:961:961::/:/usr/bin/nologin\n" +
		"alice:961:1000:1000::/home/alice:/bin/false\n" +
		":x:1001:1001::/:/bin/false\n" +
		"last:x:1002"
	if got, ok := usernameForUID(passwd, 961); !ok || got != "greeter" {
		t.Fatalf("usernameForUID(961) = %q, %v; want greeter, true", got, ok)
	}
	if got, ok := usernameForUID(passwd, 1000); !ok || got != "alice" {
		t.Fatalf("usernameForUID(1000) = %q, %v; want alice, true", got, ok)
	}
	if got, ok := usernameForUID(passwd, 1002); !ok || got != "last" {
		t.Fatalf("usernameForUID(1002) = %q, %v; want last, true", got, ok)
	}
	for _, uid := range []int{-1, 42, 1001} {
		if got, ok := usernameForUID(passwd, uid); ok {
			t.Fatalf("usernameForUID(%d) = %q, true; want no user", uid, got)
		}
	}
}
