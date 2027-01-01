// Package login runs one greetd authentication connection.
// It does not discover sessions or accounts, persist state, arm face
// recognition, or perform power actions; those remain caller responsibilities.
package login

import (
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxFrame       = 64 * 1024
	maxRequest     = 10240
	daemonTimeout  = 30 * time.Second
	connectTimeout = 5 * time.Second
)

// Command is one intention from the caller. Kind is begin, answer, cancel, or
// shutdown. SessionCommand and Env are used only by begin; Text and Token are
// used only by answer.
type Command struct {
	Kind           string
	Username       string
	SessionCommand string
	Text           string
	Env            []string
	Token          uint64
}

// Event is a presentation update. Token identifies the current prompt and is
// zero for states that do not accept an answer.
type Event struct {
	State   string
	Prompt  string
	Message string
	Token   uint64
}

type request struct {
	kind     string
	username string
	response *string
	command  string
	env      []string
}

func (r request) encode() ([]byte, error) {
	var (
		bytes []byte
		err   error
	)
	switch r.kind {
	case "create_session":
		bytes, err = json.Marshal(struct {
			Type     string `json:"type"`
			Username string `json:"username"`
		}{Type: r.kind, Username: r.username})
	case "post_auth_message_response":
		if r.response != nil && strings.ContainsRune(*r.response, '\x00') {
			return nil, errors.New("Answers cannot contain NUL characters. Nothing was sent.")
		}
		bytes, err = json.Marshal(struct {
			Type     string  `json:"type"`
			Response *string `json:"response"`
		}{Type: r.kind, Response: r.response})
	case "start_session":
		valid := r.command != "" && !strings.ContainsRune(r.command, '\x00')
		for _, variable := range r.env {
			key, _, found := strings.Cut(variable, "=")
			if !found || key == "" || strings.ContainsRune(variable, '\x00') {
				valid = false
			}
		}
		if !valid {
			return nil, errors.New("Invalid session command or environment. Nothing was sent.")
		}
		bytes, err = json.Marshal(struct {
			Type string   `json:"type"`
			Cmd  []string `json:"cmd"`
			Env  []string `json:"env"`
		}{Type: r.kind, Cmd: []string{r.command}, Env: r.env})
	case "cancel_session":
		bytes, err = json.Marshal(struct {
			Type string `json:"type"`
		}{Type: r.kind})
	default:
		return nil, errors.New("Cannot encode request. Nothing was sent.")
	}
	if err != nil {
		return nil, errors.New("Cannot encode request. Nothing was sent.")
	}
	if len(bytes) > maxRequest {
		return nil, errors.New("Encoded request exceeds the 10 KiB daemon limit. Nothing was sent.")
	}
	return bytes, nil
}

type response struct {
	Type            string  `json:"type"`
	ErrorType       *string `json:"error_type"`
	Description     *string `json:"description"`
	AuthMessageType *string `json:"auth_message_type"`
	AuthMessage     *string `json:"auth_message"`
}

func parseResponse(bytes []byte) (response, error) {
	var parsed response
	if err := json.Unmarshal(bytes, &parsed); err != nil {
		return response{}, err
	}
	invalid := errors.New("invalid daemon reply")
	switch parsed.Type {
	case "success":
		return parsed, nil
	case "error":
		if parsed.ErrorType == nil || (*parsed.ErrorType != "error" && *parsed.ErrorType != "auth_error") || parsed.Description == nil {
			return response{}, invalid
		}
		return parsed, nil
	case "auth_message":
		if parsed.AuthMessageType == nil || parsed.AuthMessage == nil {
			return response{}, invalid
		}
		switch *parsed.AuthMessageType {
		case "visible", "secret", "info", "error":
			return parsed, nil
		default:
			return response{}, invalid
		}
	default:
		return response{}, invalid
	}
}

type latch struct {
	cancel   bool
	shutdown bool
}

func (l *latch) command(command Command) {
	switch command.Kind {
	case "cancel":
		l.cancel = true
	case "shutdown":
		l.close()
	}
}

func (l *latch) close() {
	l.cancel = true
	l.shutdown = true
}

type wireResult struct {
	response response
	err      error
}

type controller struct {
	conn      net.Conn
	commands  <-chan Command
	emit      func(Event)
	timeout   time.Duration
	nextToken uint64
}

func newController(commands <-chan Command, emit func(Event)) *controller {
	return &controller{commands: commands, emit: emit, timeout: daemonTimeout}
}

func (c *controller) connect(socket string, timeout time.Duration) error {
	connection, err := (&net.Dialer{Timeout: timeout}).Dial("unix", socket)
	if err != nil {
		return err
	}
	c.conn = connection
	return nil
}

func (c *controller) view(state, message, prompt string, token uint64) {
	c.emit(Event{State: state, Prompt: prompt, Message: message, Token: token})
}

func (c *controller) wire(request request) (response, error) {
	bytes, err := request.encode()
	if err != nil {
		return response{}, err
	}
	write := func(bytes []byte) error {
		for len(bytes) > 0 {
			written, err := c.conn.Write(bytes)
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
	var header [4]byte
	binary.NativeEndian.PutUint32(header[:], uint32(len(bytes)))
	if err := write(header[:]); err != nil {
		return response{}, errors.New("Socket write failed.")
	}
	if err := write(bytes); err != nil {
		return response{}, errors.New("Socket write failed.")
	}
	if _, err := io.ReadFull(c.conn, header[:]); err != nil {
		return response{}, errors.New("Socket closed during reply.")
	}
	size := binary.NativeEndian.Uint32(header[:])
	if size == 0 || size > maxFrame {
		return response{}, errors.New("Invalid reply size.")
	}
	bytes = make([]byte, int(size))
	if _, err := io.ReadFull(c.conn, bytes); err != nil {
		return response{}, errors.New("Socket closed during reply.")
	}
	parsed, err := parseResponse(bytes)
	if err != nil {
		return response{}, errors.New("Invalid daemon reply.")
	}
	return parsed, nil
}

func (c *controller) exchange(request request, latch *latch, starting bool) (response, error) {
	// The timer and wire operation are pinned once. Commands never restart a
	// partial frame, and a timed-out socket is closed to release its reader.
	result := make(chan wireResult, 1)
	go func() {
		parsed, err := c.wire(request)
		result <- wireResult{response: parsed, err: err}
	}()
	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	for {
		select {
		case completed := <-result:
			return completed.response, completed.err
		case <-timer.C:
			_ = c.conn.Close()
			return response{}, errors.New("Daemon reply timed out.")
		case command, open := <-c.commands:
			if !open {
				c.commands = nil
				latch.close()
			} else {
				latch.command(command)
			}
			if latch.cancel && !starting {
				c.view("cancelling", "Cancelling after the pending daemon reply…", "", 0)
			}
		}
	}
}

func (c *controller) drain(latch *latch) {
	for c.commands != nil {
		select {
		case command, open := <-c.commands:
			if !open {
				c.commands = nil
				latch.close()
				return
			}
			latch.command(command)
		default:
			return
		}
	}
}

func (c *controller) waitForAnswer(kind, prompt string, token uint64, latch *latch) (request, bool) {
	for c.commands != nil {
		command, open := <-c.commands
		if !open {
			c.commands = nil
			latch.close()
			return request{}, false
		}
		if command.Kind == "answer" && command.Token == token {
			var answer *string
			if kind == "visible" || kind == "secret" {
				answer = &command.Text
			}
			request := request{kind: "post_auth_message_response", response: answer}
			if _, err := request.encode(); err != nil {
				c.view(kind, err.Error(), prompt, token)
				continue
			}
			return request, true
		}
		latch.command(command)
		if latch.cancel {
			return request{}, false
		}
	}
	latch.close()
	return request{}, false
}

func (c *controller) cleanup(latch *latch) bool {
	c.view("cancelling", "Waiting for authentication cleanup…", "", 0)
	// A complete Error reply is also a cleanup boundary: greetd removes its
	// configuring state before asking the worker to cancel.
	parsed, err := c.exchange(request{kind: "cancel_session"}, latch, false)
	return err == nil && (parsed.Type == "success" || parsed.Type == "error")
}

type attemptOutcome uint8

const (
	attemptIdle attemptOutcome = iota
	attemptDisconnected
	attemptLaunched
	attemptShutdown
)

func (c *controller) uncertain(latch *latch, message string) (attemptOutcome, string) {
	if latch.shutdown {
		c.view("disconnected", message, "", 0)
		return attemptShutdown, ""
	}
	return attemptDisconnected, message
}

func (c *controller) attempt(command Command) (attemptOutcome, string) {
	start := request{kind: "start_session", command: command.SessionCommand, env: slices.Clone(command.Env)}
	if _, err := start.encode(); err != nil {
		return attemptIdle, fmt.Sprintf("Cannot use selected session: %s", err)
	}
	latch := &latch{}
	next := request{kind: "create_session", username: command.Username}
	var failure string

authentication:
	for {
		c.view("waiting", "Waiting for authentication…", "", 0)
		parsed, err := c.exchange(next, latch, false)
		if err != nil {
			return c.uncertain(latch, fmt.Sprintf("%s Authentication cleanup is uncertain. Do not retry here; contact the administrator.", err))
		}
		c.drain(latch)
		if latch.cancel {
			failure = "Authentication cancelled."
			break
		}

		switch parsed.Type {
		case "error":
			failure = fmt.Sprintf("Authentication failed: %s", *parsed.Description)
			break authentication
		case "success":
			// This is the last cancellable boundary. StartSession is never
			// cancelled or replayed after it is written.
			c.drain(latch)
			if latch.cancel {
				failure = "Authentication cancelled."
				break authentication
			}
			c.view("starting", "Requesting session start. Cancellation is now disabled…", "", 0)
			started, err := c.exchange(start, latch, true)
			if err != nil {
				return c.uncertain(latch, "Session start outcome is unknown. It may already be scheduled. No retry or rollback was attempted; contact the administrator.")
			}
			switch started.Type {
			case "success":
				return attemptLaunched, ""
			case "error":
				failure = fmt.Sprintf("Session start rejected: %s", *started.Description)
				break authentication
			default:
				return c.uncertain(latch, "Session start outcome is unknown. It may already be scheduled. No retry or rollback was attempted; contact the administrator.")
			}
		case "auth_message":
			if c.nextToken == ^uint64(0) {
				failure = "Prompt token exhausted."
				break authentication
			}
			c.nextToken++
			token := c.nextToken
			kind := *parsed.AuthMessageType
			prompt := *parsed.AuthMessage
			c.view(kind, "", prompt, token)
			answer, answered := c.waitForAnswer(kind, prompt, token, latch)
			c.drain(latch)
			if latch.cancel || !answered {
				failure = "Authentication cancelled."
				break authentication
			}
			next = answer
		default:
			return c.uncertain(latch, "Invalid daemon reply. Authentication cleanup is uncertain. Do not retry here; contact the administrator.")
		}
	}

	if !c.cleanup(latch) {
		return c.uncertain(latch, "Authentication cleanup could not be confirmed. Retry is disabled; contact the administrator.")
	}
	c.drain(latch)
	if latch.shutdown {
		return attemptShutdown, ""
	}
	return attemptIdle, failure
}

func (c *controller) disconnected(message string) bool {
	if c.conn != nil {
		_ = c.conn.Close()
	}
	c.view("disconnected", message, "", 0)
	// A failed or uncertain connection is never replayed. Keep the caller
	// alive until its explicit shutdown so it can tear down presentation safely.
	for c.commands != nil {
		command, open := <-c.commands
		if !open {
			c.commands = nil
			break
		}
		if command.Kind == "shutdown" {
			break
		}
	}
	return false
}

func (c *controller) runConnected() bool {
	defer c.conn.Close()
	c.view("idle", "Enter your username to begin.", "", 0)
	for c.commands != nil {
		command, open := <-c.commands
		if !open {
			c.commands = nil
			return false
		}
		switch command.Kind {
		case "begin":
			if !command.validUsername() {
				continue
			}
			outcome, message := c.attempt(command)
			switch outcome {
			case attemptLaunched:
				c.view("handoff", "Session scheduled. Leaving the greeter…", "", 0)
				return true
			case attemptIdle:
				c.view("idle", message, "", 0)
			case attemptDisconnected:
				return c.disconnected(message)
			case attemptShutdown:
				return false
			}
		case "shutdown":
			return false
		}
	}
	return false
}

func (command Command) validUsername() bool {
	return command.Username != "" && len(command.Username) <= 256 && utf8.ValidString(command.Username) && !strings.ContainsFunc(command.Username, unicode.IsControl)
}

// Run connects once and runs the login protocol until shutdown or an
// acknowledged session handoff. It returns true only after greetd acknowledges
// StartSession. After a disconnect it ignores further work until shutdown.
func Run(socket string, commands <-chan Command, emit func(Event)) bool {
	controller := newController(commands, emit)
	if err := controller.connect(socket, connectTimeout); err != nil {
		return controller.disconnected("Cannot connect to greetd. No reconnect will be attempted.")
	}
	return controller.runConnected()
}
