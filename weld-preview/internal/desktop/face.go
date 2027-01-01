package desktop

import (
	"context"
	"fmt"
	"log"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	zdrDestination = "org.zdr.Authenticator"
	zdrPath        = dbus.ObjectPath("/org/zdr/Authenticator")
	zdrInterface   = "org.zdr.Authenticator"
	greetdService  = "greetd"
)

// FaceEvent is a complete face-state snapshot. Feedback never replaces the
// accompanying availability and enrolled-user state.
type FaceEvent struct {
	Available bool
	Users     []string
	Feedback  string
}

// Face holds one greeter agent's one-shot consent state.
type Face struct {
	mu        sync.Mutex
	available bool
	armed     string
	active    string
	users     map[string]struct{}

	checks  chan string
	runOnce atomic.Bool

	passwdPath string
	euid       int
}

// NewFace constructs an inactive face agent. Run must be called once to
// connect it to the bus selected by DBUS_SYSTEM_BUS_ADDRESS.
func NewFace() *Face {
	return &Face{
		users:      make(map[string]struct{}),
		checks:     make(chan string, 16),
		passwdPath: "/etc/passwd",
		euid:       os.Geteuid(),
	}
}

// Check asks whether username is enrolled. It never waits for D-Bus or for a
// full queue; as in the Rust greeter, a full queue drops the new request.
func (f *Face) Check(username string) {
	if username == "" {
		return
	}
	select {
	case f.checks <- username:
	default:
	}
}

// Arm consent for username's next greetd request. It is a no-op while the
// agent is unavailable and never performs I/O.
func (f *Face) Arm(username string) {
	if username == "" {
		return
	}
	f.mu.Lock()
	if f.available {
		f.armed = username
	}
	f.mu.Unlock()
}

// Disarm clears pending consent and active feedback without performing I/O.
func (f *Face) Disarm() {
	f.mu.Lock()
	f.armed = ""
	f.active = ""
	f.mu.Unlock()
}

// Run blocks until the context ends, the bus closes, or the pinned zdr owner
// disappears. Any return makes face sign-in unavailable; password sign-in is
// independent. A Face has one run because the Rust agent has no reconnect loop.
func (f *Face) Run(ctx context.Context, emit func(FaceEvent)) {
	if !f.runOnce.CompareAndSwap(false, true) {
		return
	}
	if emit == nil {
		emit = func(FaceEvent) {}
	}
	var client *busClient
	defer func() {
		f.setAvailable(false)
		client.close()
		f.publish(emit, "")
	}()
	if ctx == nil {
		return
	}

	setup, cancelSetup := context.WithTimeout(ctx, setupTimeout)
	var err error
	client, err = dialSystemBus(ctx, setup)
	cancelSetup()
	if err != nil {
		log.Printf("desktop: face agent unavailable: %v", err)
		return
	}

	ownerCtx, cancelOwner := context.WithTimeout(ctx, setupTimeout)
	owner, err := client.owner(ownerCtx, zdrDestination)
	cancelOwner()
	if err != nil {
		log.Printf("desktop: face agent unavailable: %v", err)
		return
	}
	call := func(timeout time.Duration, method string, args []any, reply ...any) error {
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return client.call(callCtx, owner, zdrPath, zdrInterface, method, args, reply...)
	}

	var serverInfo string
	var serverReady bool
	if err := call(setupTimeout, "ServerInfo", nil, &serverInfo, &serverReady); err != nil {
		log.Printf("desktop: face agent unavailable: %v", err)
		return
	}
	own, err := f.ownUsername()
	if err != nil {
		log.Printf("desktop: face agent unavailable: %v", err)
		return
	}
	// A successful probe authorizes this UID as greeter. Its boolean result
	// describes the greeter's own enrollment and deliberately does not gate
	// registration.
	var ownEnrolled bool
	if err := call(setupTimeout, "HasTemplates", []any{own}, &ownEnrolled); err != nil {
		log.Printf("desktop: face agent unavailable: %v", err)
		return
	}

	signals := make(chan *dbus.Signal, 32)
	client.conn.Signal(signals)
	matches := [][]dbus.MatchOption{
		{
			dbus.WithMatchSender(owner),
			dbus.WithMatchObjectPath(zdrPath),
			dbus.WithMatchInterface(zdrInterface),
			dbus.WithMatchMember("AuthRequested"),
		},
		{
			dbus.WithMatchSender(owner),
			dbus.WithMatchObjectPath(zdrPath),
			dbus.WithMatchInterface(zdrInterface),
			dbus.WithMatchMember("AuthFeedback"),
		},
		{
			dbus.WithMatchSender(dbusDestination),
			dbus.WithMatchObjectPath(dbusPath),
			dbus.WithMatchInterface(dbusInterface),
			dbus.WithMatchMember("NameOwnerChanged"),
			dbus.WithMatchArg(0, zdrDestination),
		},
	}
	// Subscribe before RegisterAgent so no consent request can be missed.
	for _, match := range matches {
		matchCtx, cancelMatch := context.WithTimeout(ctx, setupTimeout)
		err := client.addMatch(matchCtx, match...)
		cancelMatch()
		if err != nil {
			log.Printf("desktop: face agent unavailable: %v", err)
			return
		}
	}
	if err := call(setupTimeout, "RegisterAgent", nil); err != nil {
		log.Printf("desktop: face agent unavailable: %v", err)
		return
	}

	f.setAvailable(true)
	f.publish(emit, "")
	checked := make(map[string]struct{})
	for {
		select {
		case <-ctx.Done():
			return
		case <-client.conn.Context().Done():
			return
		case signal, ok := <-signals:
			if !ok {
				return
			}
			if f.handleSignal(ctx, client, owner, signal, emit) {
				return
			}
		case user := <-f.checks:
			if _, duplicate := checked[user]; duplicate {
				continue
			}
			checked[user] = struct{}{}
			if event, ok := f.checkEnrollment(ctx, client, owner, user); ok {
				emit(event)
			}
		}
	}
}

func (f *Face) setAvailable(available bool) {
	f.mu.Lock()
	f.available = available
	if !available {
		f.armed = ""
		f.active = ""
	}
	f.mu.Unlock()
}

// eventLocked returns a sorted copy so callers cannot mutate Face state.
// f.mu must be held by the caller.
func (f *Face) eventLocked(feedback string) FaceEvent {
	users := slices.Sorted(maps.Keys(f.users))
	if users == nil {
		users = []string{}
	}
	return FaceEvent{Available: f.available, Users: users, Feedback: feedback}
}

func (f *Face) publish(emit func(FaceEvent), feedback string) {
	f.mu.Lock()
	event := f.eventLocked(feedback)
	f.mu.Unlock()
	// User callbacks run without the state lock so they can safely call Arm,
	// Disarm, or Check even when they block.
	emit(event)
}

func (f *Face) checkEnrollment(
	ctx context.Context,
	client *busClient,
	owner string,
	username string,
) (FaceEvent, bool) {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	var enrolled bool
	err := client.call(
		callCtx, owner, zdrPath, zdrInterface, "HasTemplates",
		[]any{username}, &enrolled,
	)
	cancel()
	if err != nil || !enrolled {
		return FaceEvent{}, false
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.available {
		return FaceEvent{}, false
	}
	if _, exists := f.users[username]; exists {
		return FaceEvent{}, false
	}
	if f.users == nil {
		f.users = make(map[string]struct{})
	}
	f.users[username] = struct{}{}
	return f.eventLocked(""), true
}

// handleSignal returns true when the pinned service owner is gone or its
// ownership signal is malformed, which fails closed to unavailable.
func (f *Face) handleSignal(
	ctx context.Context,
	client *busClient,
	owner string,
	signal *dbus.Signal,
	emit func(FaceEvent),
) bool {
	if signal.Sender == dbusDestination &&
		signal.Path == dbusPath &&
		signal.Name == dbusInterface+".NameOwnerChanged" {
		if len(signal.Body) != 3 {
			return true
		}
		name, nameOK := signal.Body[0].(string)
		oldOwner, oldOK := signal.Body[1].(string)
		newOwner, newOK := signal.Body[2].(string)
		if !nameOK || !oldOK || !newOK {
			return true
		}
		return name == zdrDestination && oldOwner == owner && newOwner != owner
	}

	// Match rules provide the first filter; these checks pin the identity and
	// object again at the point where consent or feedback is acted upon.
	if signal.Sender != owner || signal.Path != zdrPath {
		return false
	}
	switch signal.Name {
	case zdrInterface + ".AuthRequested":
		id, username, service, ok := authRequestArgs(signal.Body)
		if !ok || service != greetdService {
			return false
		}
		approved := f.decide(id, username, service)
		callCtx, cancel := context.WithTimeout(ctx, callTimeout)
		err := client.call(
			callCtx, owner, zdrPath, zdrInterface, "Respond",
			[]any{id, approved},
		)
		cancel()
		if err != nil {
			log.Printf("desktop: zdr consent response failed: %v", err)
		}
	case zdrInterface + ".AuthFeedback":
		id, kind, ok := authFeedbackArgs(signal.Body)
		if !ok {
			return false
		}
		if event, ok := f.feedback(id, kind); ok {
			emit(event)
		}
	}
	return false
}

// decide consumes a matching arm exactly once and tracks only that request
// for feedback. Every other request is denied.
func (f *Face) decide(requestID, username, service string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.available || requestID == "" || username == "" ||
		service != greetdService || f.armed == "" || f.armed != username {
		return false
	}
	f.armed = ""
	f.active = requestID
	return true
}

func (f *Face) feedback(requestID, kind string) (FaceEvent, bool) {
	text, known := feedbackText(kind)
	if !known {
		return FaceEvent{}, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active == "" || f.active != requestID {
		return FaceEvent{}, false
	}
	if kind == "matched" || kind == "not-matched" || kind == "error" {
		f.active = ""
	}
	return f.eventLocked(text), true
}

// feedbackText fixes display text and never renders daemon-provided free-form
// messages. Unknown kinds remain silent.
func feedbackText(kind string) (string, bool) {
	switch kind {
	case "capturing":
		return "Look at the camera…", true
	case "no-face":
		return "No face in view…", true
	case "multiple-faces":
		return "Multiple faces in view…", true
	case "too-dark":
		return "Too dark to recognize a face…", true
	case "too-bright":
		return "Too bright to recognize a face…", true
	case "matched":
		return "Face matched.", true
	case "not-matched":
		return "Face not recognized.", true
	case "error":
		return "Face recognition failed.", true
	default:
		return "", false
	}
}

func authRequestArgs(body []any) (string, string, string, bool) {
	if len(body) != 5 {
		return "", "", "", false
	}
	var stringsFound [5]string
	for i, value := range body {
		text, ok := value.(string)
		if !ok {
			return "", "", "", false
		}
		stringsFound[i] = text
	}
	return stringsFound[0], stringsFound[1], stringsFound[2], true
}

func authFeedbackArgs(body []any) (string, string, bool) {
	if len(body) != 3 {
		return "", "", false
	}
	id, idOK := body[0].(string)
	kind, kindOK := body[1].(string)
	_, messageOK := body[2].(string)
	return id, kind, idOK && kindOK && messageOK
}

func (f *Face) ownUsername() (string, error) {
	passwd, err := os.ReadFile(f.passwdPath)
	if err != nil {
		return "", fmt.Errorf("desktop: read greeter account: %w", err)
	}
	if username, ok := usernameForUID(string(passwd), f.euid); ok {
		return username, nil
	}
	return "", fmt.Errorf("desktop: no passwd entry for greeter uid %d", f.euid)
}

// usernameForUID matches the third passwd field, not a substring or a name.
func usernameForUID(passwd string, uid int) (string, bool) {
	if uid < 0 {
		return "", false
	}
	for line := range strings.SplitSeq(passwd, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || name == "" {
			continue
		}
		_, rest, ok = strings.Cut(rest, ":")
		if !ok {
			continue
		}
		uidText, _, _ := strings.Cut(rest, ":")
		parsed, err := strconv.ParseUint(uidText, 10, 32)
		if err == nil && parsed == uint64(uid) {
			return name, true
		}
	}
	return "", false
}
