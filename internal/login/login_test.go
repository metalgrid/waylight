package login

import (
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testTimeout = 2 * time.Second

type daemonRequest struct {
	Type        string   `json:"type"`
	Username    string   `json:"username"`
	Response    *string  `json:"response"`
	HasResponse bool     `json:"-"`
	Cmd         []string `json:"cmd"`
	Env         []string `json:"env"`
}

type daemonConn struct {
	conn net.Conn
}

func (d daemonConn) readRequest() (daemonRequest, error) {
	var header [4]byte
	if _, err := io.ReadFull(d.conn, header[:]); err != nil {
		return daemonRequest{}, err
	}
	size := binary.NativeEndian.Uint32(header[:])
	if size == 0 || size > maxRequest {
		return daemonRequest{}, fmt.Errorf("invalid request size %d", size)
	}
	bytes := make([]byte, int(size))
	if _, err := io.ReadFull(d.conn, bytes); err != nil {
		return daemonRequest{}, err
	}
	var request daemonRequest
	if err := json.Unmarshal(bytes, &request); err != nil {
		return daemonRequest{}, err
	}
	var fields map[string]any
	if err := json.Unmarshal(bytes, &fields); err != nil {
		return daemonRequest{}, err
	}
	_, request.HasResponse = fields["response"]
	return request, nil
}

func (d daemonConn) writeRaw(bytes []byte) error {
	for len(bytes) > 0 {
		written, err := d.conn.Write(bytes)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		bytes = bytes[written:]
	}
	return nil
}

func (d daemonConn) writeJSON(value any) error {
	bytes, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var header [4]byte
	binary.NativeEndian.PutUint32(header[:], uint32(len(bytes)))
	if err := d.writeRaw(header[:]); err != nil {
		return err
	}
	return d.writeRaw(bytes)
}

func successResponse() map[string]string {
	return map[string]string{"type": "success"}
}

func errorResponse(description string) map[string]string {
	return map[string]string{"type": "error", "error_type": "auth_error", "description": description}
}

func promptResponse(kind, prompt string) map[string]string {
	return map[string]string{"type": "auth_message", "auth_message_type": kind, "auth_message": prompt}
}

type fakeSocket struct {
	socket   string
	listener net.Listener
	accepted chan net.Conn
	done     chan error
}

func newFakeSocket(t *testing.T, handler func(daemonConn) error) *fakeSocket {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "greetd.sock"))
	if err != nil {
		t.Fatalf("listen on fake greetd socket: %v", err)
	}
	fake := &fakeSocket{
		socket:   listener.Addr().String(),
		listener: listener,
		accepted: make(chan net.Conn, 1),
		done:     make(chan error, 1),
	}
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			fake.done <- err
			return
		}
		fake.accepted <- connection
		_ = listener.Close() // A second Run connection must fail, not go unnoticed.
		defer connection.Close()
		fake.done <- handler(daemonConn{conn: connection})
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case connection := <-fake.accepted:
			_ = connection.Close()
		default:
		}
	})
	return fake
}

func (f *fakeSocket) wait(t *testing.T) {
	t.Helper()
	select {
	case err := <-f.done:
		if err != nil {
			t.Errorf("fake daemon: %v", err)
		}
	case <-time.After(testTimeout):
		t.Error("fake daemon did not finish")
	}
}

func startRun(t *testing.T, socket string) (chan Command, chan Event, <-chan bool) {
	t.Helper()
	commands := make(chan Command, 64)
	events := make(chan Event, 128)
	result := make(chan bool, 1)
	t.Cleanup(func() { close(commands) })
	go func() {
		result <- Run(socket, commands, func(event Event) { events <- event })
	}()
	return commands, events, result
}

func waitEvent(t *testing.T, events <-chan Event, state string) Event {
	t.Helper()
	timer := time.NewTimer(testTimeout)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if event.State == state {
				return event
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %q event", state)
		}
	}
}

func waitResult(t *testing.T, result <-chan bool) bool {
	t.Helper()
	select {
	case acknowledged := <-result:
		return acknowledged
	case <-time.After(testTimeout):
		t.Fatal("Run did not return")
		return false
	}
}

func assertQuiet(t *testing.T, events <-chan Event, result <-chan bool) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected event after terminal boundary: %+v", event)
	case acknowledged := <-result:
		t.Fatalf("Run returned early with %t", acknowledged)
	case <-time.After(30 * time.Millisecond):
	}
}

func validBegin(username string) Command {
	return Command{
		Kind:           "begin",
		Username:       username,
		SessionCommand: "'/usr/bin/true'",
		Env:            []string{"XDG_SESSION_TYPE=wayland"},
	}
}

func TestRunPromptsStaleAnswersAndAcknowledgedHandoff(t *testing.T) {
	allowStartReply := make(chan struct{})
	fake := newFakeSocket(t, func(daemon daemonConn) error {
		request, err := daemon.readRequest()
		if err != nil {
			return err
		}
		if request.Type != "create_session" || request.Username != "sample" {
			return fmt.Errorf("unexpected create request: %+v", request)
		}
		kinds := []string{"secret", "visible", "info", "error"}
		for index, kind := range kinds {
			if err := daemon.writeJSON(promptResponse(kind, "arbitrary <b>prompt</b>")); err != nil {
				return err
			}
			request, err := daemon.readRequest()
			if err != nil {
				return err
			}
			if request.Type != "post_auth_message_response" || !request.HasResponse {
				return fmt.Errorf("unexpected answer request: %+v", request)
			}
			if index < 2 {
				if request.Response == nil || *request.Response != "" {
					return fmt.Errorf("answer %d was not an empty string: %+v", index, request)
				}
			} else if request.Response != nil {
				return fmt.Errorf("informational answer %d contained text: %+v", index, request)
			}
		}
		if err := daemon.writeJSON(successResponse()); err != nil {
			return err
		}
		request, err = daemon.readRequest()
		if err != nil {
			return err
		}
		if request.Type != "start_session" || len(request.Cmd) != 1 || request.Cmd[0] != "'/usr/bin/true'" || len(request.Env) != 1 || request.Env[0] != "XDG_SESSION_TYPE=wayland" {
			return fmt.Errorf("unexpected start request: %+v", request)
		}
		<-allowStartReply
		return daemon.writeJSON(successResponse())
	})
	commands, events, result := startRun(t, fake.socket)
	waitEvent(t, events, "idle")
	commands <- validBegin("sample")

	for index, kind := range []string{"secret", "visible", "info", "error"} {
		prompt := waitEvent(t, events, kind)
		token := uint64(index + 1)
		if prompt.Token != token || prompt.Prompt != "arbitrary <b>prompt</b>" {
			t.Fatalf("unexpected prompt: %+v", prompt)
		}
		commands <- Command{Kind: "answer", Token: token + 100, Text: "stale"}
		if index == 0 {
			for _, text := range []string{strings.Repeat("a", maxRequest), strings.Repeat("\x01", 2000), "sample\x00suffix"} {
				commands <- Command{Kind: "answer", Token: token, Text: text}
				rejected := waitEvent(t, events, kind)
				if rejected.Token != token || rejected.Prompt != prompt.Prompt || !strings.Contains(rejected.Message, "Nothing was sent.") {
					t.Fatalf("invalid answer did not preserve prompt: %+v", rejected)
				}
			}
		}
		text := ""
		if index >= 2 {
			text = "not sent for informational prompts"
		}
		commands <- Command{Kind: "answer", Token: token, Text: text}
	}

	waitEvent(t, events, "starting")
	assertQuiet(t, events, result)
	close(allowStartReply)
	waitEvent(t, events, "handoff")
	if acknowledged := waitResult(t, result); !acknowledged {
		t.Fatal("acknowledged handoff returned false")
	}
	fake.wait(t)
}

func TestCancelPreservesFragmentedReplyThenCleanupBarrierAndRetry(t *testing.T) {
	partial := make(chan struct{})
	cancelObserved := make(chan struct{})
	fake := newFakeSocket(t, func(daemon daemonConn) error {
		request, err := daemon.readRequest()
		if err != nil || request.Type != "create_session" {
			return fmt.Errorf("first create: %+v, %v", request, err)
		}
		body, err := json.Marshal(successResponse())
		if err != nil {
			return err
		}
		var header [4]byte
		binary.NativeEndian.PutUint32(header[:], uint32(len(body)))
		if err := daemon.writeRaw(header[:2]); err != nil {
			return err
		}
		close(partial)
		<-cancelObserved
		if err := daemon.writeRaw(header[2:]); err != nil {
			return err
		}
		if err := daemon.writeRaw(body[:3]); err != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
		if err := daemon.writeRaw(body[3:]); err != nil {
			return err
		}
		request, err = daemon.readRequest()
		if err != nil || request.Type != "cancel_session" {
			return fmt.Errorf("first cleanup: %+v, %v", request, err)
		}
		// A complete Error is a confirmed cleanup boundary.
		if err := daemon.writeJSON(errorResponse("cleanup complete")); err != nil {
			return err
		}
		request, err = daemon.readRequest()
		if err != nil || request.Type != "create_session" || request.Username != "sample" {
			return fmt.Errorf("retry create: %+v, %v", request, err)
		}
		if err := daemon.writeJSON(errorResponse("test failure")); err != nil {
			return err
		}
		request, err = daemon.readRequest()
		if err != nil || request.Type != "cancel_session" {
			return fmt.Errorf("second cleanup: %+v, %v", request, err)
		}
		return daemon.writeJSON(successResponse())
	})
	commands, events, result := startRun(t, fake.socket)
	waitEvent(t, events, "idle")
	commands <- validBegin("sample")
	<-partial
	commands <- Command{Kind: "cancel"}
	cancelling := waitEvent(t, events, "cancelling")
	if !strings.Contains(cancelling.Message, "pending daemon reply") {
		t.Fatalf("cancel restarted or skipped the exchange: %+v", cancelling)
	}
	close(cancelObserved)
	idle := waitEvent(t, events, "idle")
	if idle.Message != "Authentication cancelled." {
		t.Fatalf("unexpected cancellation result: %+v", idle)
	}

	commands <- validBegin("sample")
	idle = waitEvent(t, events, "idle")
	if idle.Message != "Authentication failed: test failure" {
		t.Fatalf("confirmed cleanup did not permit retry: %+v", idle)
	}
	commands <- Command{Kind: "shutdown"}
	if acknowledged := waitResult(t, result); acknowledged {
		t.Fatal("shutdown returned true")
	}
	fake.wait(t)
}

func TestFailedCleanupAndStartEOFDisallowReplay(t *testing.T) {
	for _, test := range []struct {
		name        string
		starting    bool
		wantMessage string
	}{
		{name: "cleanup", wantMessage: "Authentication cleanup could not be confirmed"},
		{name: "start", starting: true, wantMessage: "Session start outcome is unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeSocket(t, func(daemon daemonConn) error {
				request, err := daemon.readRequest()
				if err != nil || request.Type != "create_session" {
					return fmt.Errorf("create: %+v, %v", request, err)
				}
				if test.starting {
					if err := daemon.writeJSON(successResponse()); err != nil {
						return err
					}
					request, err = daemon.readRequest()
					if err != nil || request.Type != "start_session" {
						return fmt.Errorf("start: %+v, %v", request, err)
					}
					return nil // EOF makes the acknowledged-start outcome unknown.
				}
				if err := daemon.writeJSON(errorResponse("test failure")); err != nil {
					return err
				}
				request, err = daemon.readRequest()
				if err != nil || request.Type != "cancel_session" {
					return fmt.Errorf("cleanup: %+v, %v", request, err)
				}
				return nil // EOF leaves cleanup unconfirmed.
			})
			commands, events, result := startRun(t, fake.socket)
			waitEvent(t, events, "idle")
			commands <- validBegin("sample")
			disconnected := waitEvent(t, events, "disconnected")
			if !strings.Contains(disconnected.Message, test.wantMessage) {
				t.Fatalf("unexpected disconnect: %+v", disconnected)
			}
			commands <- validBegin("replacement")
			assertQuiet(t, events, result)
			commands <- Command{Kind: "shutdown"}
			if acknowledged := waitResult(t, result); acknowledged {
				t.Fatal("disconnected Run returned true")
			}
			fake.wait(t)
		})
	}
}

func TestExchangeTimeoutDisconnectsAndWaitsForShutdown(t *testing.T) {
	release := make(chan struct{})
	fake := newFakeSocket(t, func(daemon daemonConn) error {
		request, err := daemon.readRequest()
		if err != nil || request.Type != "create_session" {
			return fmt.Errorf("create: %+v, %v", request, err)
		}
		<-release
		return nil
	})
	commands := make(chan Command, 16)
	events := make(chan Event, 32)
	controller := newController(commands, func(event Event) { events <- event })
	controller.timeout = 30 * time.Millisecond
	if err := controller.connect(fake.socket, time.Second); err != nil {
		t.Fatalf("connect controller: %v", err)
	}
	result := make(chan bool, 1)
	t.Cleanup(func() { close(commands) })
	go func() { result <- controller.runConnected() }()

	waitEvent(t, events, "idle")
	commands <- validBegin("sample")
	disconnected := waitEvent(t, events, "disconnected")
	if !strings.Contains(disconnected.Message, "Daemon reply timed out.") {
		t.Fatalf("unexpected timeout event: %+v", disconnected)
	}
	close(release)
	fake.wait(t)
	commands <- validBegin("replacement")
	assertQuiet(t, events, result)
	commands <- Command{Kind: "shutdown"}
	if acknowledged := waitResult(t, result); acknowledged {
		t.Fatal("timed-out Run returned true")
	}
}

func TestConnectFailureWaitsForShutdown(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "missing.sock")
	commands, events, result := startRun(t, socket)
	waitEvent(t, events, "disconnected")
	commands <- validBegin("sample")
	assertQuiet(t, events, result)
	commands <- Command{Kind: "shutdown"}
	if acknowledged := waitResult(t, result); acknowledged {
		t.Fatal("failed connection returned true")
	}
}

func TestShutdownCleansPendingAuthAndCannotCancelStartedSession(t *testing.T) {
	t.Run("authentication", func(t *testing.T) {
		fake := newFakeSocket(t, func(daemon daemonConn) error {
			request, err := daemon.readRequest()
			if err != nil || request.Type != "create_session" {
				return fmt.Errorf("create: %+v, %v", request, err)
			}
			if err := daemon.writeJSON(promptResponse("secret", "Password")); err != nil {
				return err
			}
			request, err = daemon.readRequest()
			if err != nil || request.Type != "cancel_session" {
				return fmt.Errorf("cleanup: %+v, %v", request, err)
			}
			return daemon.writeJSON(successResponse())
		})
		commands := make(chan Command)
		events := make(chan Event, 32)
		result := make(chan bool, 1)
		t.Cleanup(func() { close(commands) })
		go func() { result <- Run(fake.socket, commands, func(event Event) { events <- event }) }()
		waitEvent(t, events, "idle")
		commands <- validBegin("sample")
		waitEvent(t, events, "secret")
		commands <- Command{Kind: "shutdown"}
		if acknowledged := waitResult(t, result); acknowledged {
			t.Fatal("shutdown during authentication returned true")
		}
		waitEvent(t, events, "cancelling")
		fake.wait(t)
	})

	t.Run("starting", func(t *testing.T) {
		startReceived := make(chan struct{})
		allowReply := make(chan struct{})
		fake := newFakeSocket(t, func(daemon daemonConn) error {
			request, err := daemon.readRequest()
			if err != nil || request.Type != "create_session" {
				return fmt.Errorf("create: %+v, %v", request, err)
			}
			if err := daemon.writeJSON(successResponse()); err != nil {
				return err
			}
			request, err = daemon.readRequest()
			if err != nil || request.Type != "start_session" {
				return fmt.Errorf("start: %+v, %v", request, err)
			}
			close(startReceived)
			<-allowReply
			if err := daemon.conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
				return err
			}
			var byte [1]byte
			read, err := daemon.conn.Read(byte[:])
			if read != 0 {
				return fmt.Errorf("start was cancelled after the irreversible boundary: %x", byte[:read])
			}
			if networkError, ok := err.(net.Error); !ok || !networkError.Timeout() {
				return fmt.Errorf("read while start reply was pending: %v", err)
			}
			if err := daemon.conn.SetReadDeadline(time.Time{}); err != nil {
				return err
			}
			return daemon.writeJSON(successResponse())
		})
		commands := make(chan Command)
		events := make(chan Event, 32)
		result := make(chan bool, 1)
		t.Cleanup(func() { close(commands) })
		go func() { result <- Run(fake.socket, commands, func(event Event) { events <- event }) }()
		waitEvent(t, events, "idle")
		commands <- validBegin("sample")
		waitEvent(t, events, "starting")
		<-startReceived
		commands <- Command{Kind: "shutdown"}
		close(allowReply)
		if acknowledged := waitResult(t, result); !acknowledged {
			t.Fatal("acknowledged start did not hand off after shutdown")
		}
		waitEvent(t, events, "handoff")
		fake.wait(t)
	})
}

func TestInvalidSessionIsRejectedBeforeAuthentication(t *testing.T) {
	for _, test := range []struct {
		name    string
		command string
		env     []string
	}{
		{name: "empty command", command: "", env: []string{"KEY=value"}},
		{name: "NUL command", command: "sample\x00suffix", env: []string{"KEY=value"}},
		{name: "large command", command: strings.Repeat("a", maxRequest), env: []string{"KEY=value"}},
		{name: "empty environment key", command: "true", env: []string{"=empty-key"}},
		{name: "NUL environment", command: "true", env: []string{"KEY=sample\x00suffix"}},
		{name: "missing environment separator", command: "true", env: []string{"KEY"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeSocket(t, func(daemon daemonConn) error {
				var byte [1]byte
				read, err := daemon.conn.Read(byte[:])
				if read != 0 {
					return fmt.Errorf("invalid session reached socket: %x", byte[:read])
				}
				if err == nil {
					return errors.New("read returned no data and no error")
				}
				return nil // The test shuts down after observing the local rejection.
			})
			commands, events, result := startRun(t, fake.socket)
			waitEvent(t, events, "idle")
			command := validBegin("sample")
			command.SessionCommand = test.command
			command.Env = test.env
			commands <- command
			idle := waitEvent(t, events, "idle")
			if !strings.Contains(idle.Message, "Cannot use selected session:") || !strings.Contains(idle.Message, "Nothing was sent.") {
				t.Fatalf("unexpected invalid-session event: %+v", idle)
			}
			commands <- Command{Kind: "shutdown"}
			if acknowledged := waitResult(t, result); acknowledged {
				t.Fatal("invalid session returned true")
			}
			fake.wait(t)
		})
	}
}

func TestRunIgnoresInvalidUsernameWithoutSocketWrite(t *testing.T) {
	fake := newFakeSocket(t, func(daemon daemonConn) error {
		var byte [1]byte
		read, _ := daemon.conn.Read(byte[:])
		if read != 0 {
			return fmt.Errorf("invalid username reached socket: %x", byte[:read])
		}
		return nil
	})
	commands, events, result := startRun(t, fake.socket)
	waitEvent(t, events, "idle")
	commands <- validBegin("bad\x00name")
	assertQuiet(t, events, result)
	commands <- Command{Kind: "shutdown"}
	if acknowledged := waitResult(t, result); acknowledged {
		t.Fatal("invalid username returned true")
	}
	fake.wait(t)
}

func TestRequestLimitAndWireShapes(t *testing.T) {
	text := strings.Repeat("a", maxRequest-51)
	encoded, err := (request{kind: "post_auth_message_response", response: &text}).encode()
	if err != nil {
		t.Fatalf("encode boundary request: %v", err)
	}
	if len(encoded) != maxRequest {
		t.Fatalf("boundary request has %d bytes, want %d", len(encoded), maxRequest)
	}
	text += "a"
	if _, err := (request{kind: "post_auth_message_response", response: &text}).encode(); err == nil || !strings.Contains(err.Error(), "10 KiB") {
		t.Fatalf("oversized request error = %v", err)
	}

	empty := ""
	for _, test := range []struct {
		request request
		want    string
	}{
		{request: request{kind: "create_session", username: "sample"}, want: `{"type":"create_session","username":"sample"}`},
		{request: request{kind: "post_auth_message_response", response: &empty}, want: `{"type":"post_auth_message_response","response":""}`},
		{request: request{kind: "post_auth_message_response"}, want: `{"type":"post_auth_message_response","response":null}`},
		{request: request{kind: "start_session", command: "true", env: []string{"KEY=value"}}, want: `{"type":"start_session","cmd":["true"],"env":["KEY=value"]}`},
		{request: request{kind: "cancel_session"}, want: `{"type":"cancel_session"}`},
	} {
		encoded, err := test.request.encode()
		if err != nil {
			t.Errorf("encode %s: %v", test.request.kind, err)
			continue
		}
		if string(encoded) != test.want {
			t.Errorf("encode %s = %s, want %s", test.request.kind, encoded, test.want)
		}
	}
}

func TestWireRejectsMalformedFrames(t *testing.T) {
	header := func(size uint32) []byte {
		bytes := make([]byte, 4)
		binary.NativeEndian.PutUint32(bytes, size)
		return bytes
	}
	for _, test := range []struct {
		name  string
		frame []byte
		want  string
	}{
		{name: "EOF", frame: []byte{}, want: "Socket closed during reply."},
		{name: "zero size", frame: header(0), want: "Invalid reply size."},
		{name: "oversized", frame: header(maxFrame + 1), want: "Invalid reply size."},
		{name: "invalid JSON", frame: append(header(2), 'x', 'x'), want: "Invalid daemon reply."},
		{name: "partial header", frame: []byte{1, 0}, want: "Socket closed during reply."},
		{name: "partial body", frame: append(header(4), 'x'), want: "Socket closed during reply."},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, server := net.Pipe()
			controller := newController(nil, func(Event) {})
			controller.conn = client
			done := make(chan error, 1)
			go func() {
				daemon := daemonConn{conn: server}
				_, err := daemon.readRequest()
				if err == nil && len(test.frame) > 0 {
					err = daemon.writeRaw(test.frame)
				}
				_ = server.Close()
				done <- err
			}()
			_, err := controller.wire(request{kind: "cancel_session"})
			if err == nil || err.Error() != test.want {
				t.Errorf("wire error = %v, want %q", err, test.want)
			}
			_ = client.Close()
			if err := <-done; err != nil {
				t.Errorf("fake daemon: %v", err)
			}
		})
	}
}

func TestParseResponseRejectsIncompleteMessages(t *testing.T) {
	for _, input := range []string{
		`{"type":"unknown"}`,
		`{"type":"error","error_type":"auth_error"}`,
		`{"type":"error","error_type":"other","description":"failure"}`,
		`{"type":"auth_message","auth_message_type":"secret"}`,
		`{"type":"auth_message","auth_message_type":"other","auth_message":"prompt"}`,
	} {
		if _, err := parseResponse([]byte(input)); err == nil {
			t.Errorf("parseResponse(%s) succeeded", input)
		}
	}
}

func TestCommandUsernameValidation(t *testing.T) {
	for _, test := range []struct {
		username string
		valid    bool
	}{
		{username: "sample", valid: true},
		{username: strings.Repeat("é", 128), valid: true},
		{username: "", valid: false},
		{username: strings.Repeat("a", 257), valid: false},
		{username: strings.Repeat("é", 129), valid: false},
		{username: "bad\x00name", valid: false},
		{username: "bad\nname", valid: false},
		{username: string([]byte{0xff}), valid: false},
	} {
		if actual := (Command{Username: test.username}).validUsername(); actual != test.valid {
			t.Errorf("validUsername(%q) = %t, want %t", test.username, actual, test.valid)
		}
	}
}
