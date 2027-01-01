// Package desktop connects the greeter to zdr consent and logind power
// services. It verifies D-Bus sender identity and fails closed; face
// verification and password fallback remain outside this package.
package desktop

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	dbusDestination = "org.freedesktop.DBus"
	dbusPath        = dbus.ObjectPath("/org/freedesktop/DBus")
	dbusInterface   = "org.freedesktop.DBus"

	setupTimeout = 3 * time.Second
	callTimeout  = 5 * time.Second
)

// busClient pins method replies to the unique destination of each call.
// Godbus otherwise matches replies only by serial number.
type busClient struct {
	conn   *dbus.Conn
	cancel context.CancelFunc

	mu          sync.Mutex
	callSenders map[uint32]string
}

// dialSystemBus uses DBUS_SYSTEM_BUS_ADDRESS when present, allowing tests to
// select a private bus. The setup deadline does not become the connection's
// lifetime deadline after a successful dial.
func dialSystemBus(lifetime, setup context.Context) (*busClient, error) {
	if lifetime == nil || setup == nil {
		return nil, fmt.Errorf("desktop: nil D-Bus context")
	}

	client := &busClient{callSenders: make(map[uint32]string)}
	connCtx, cancel := context.WithCancel(lifetime)
	type dialResult struct {
		conn *dbus.Conn
		err  error
	}
	results := make(chan dialResult, 1)
	go func() {
		conn, err := dbus.ConnectSystemBus(
			dbus.WithContext(connCtx),
			dbus.WithIncomingInterceptor(client.verifyReply),
			dbus.WithOutgoingInterceptor(client.trackCall),
		)
		if connCtx.Err() != nil || setup.Err() != nil {
			if conn != nil {
				_ = conn.Close()
			}
			if err == nil {
				err = setup.Err()
			}
			if err == nil {
				err = connCtx.Err()
			}
		}
		results <- dialResult{conn: conn, err: err}
	}()

	select {
	case result := <-results:
		if result.err != nil {
			cancel()
			if result.conn != nil {
				_ = result.conn.Close()
			}
			return nil, fmt.Errorf("desktop: system bus unavailable: %w", result.err)
		}
		client.conn = result.conn
		client.cancel = cancel
		return client, nil
	case <-setup.Done():
		cancel()
		// If dialing won the race with the deadline, do not leak its conn.
		select {
		case result := <-results:
			if result.conn != nil {
				_ = result.conn.Close()
			}
		default:
		}
		return nil, fmt.Errorf("desktop: system bus setup failed: %w", setup.Err())
	}
}

func (c *busClient) close() {
	if c == nil {
		return
	}
	if c.conn != nil {
		_ = c.conn.Close()
	}
	if c.cancel != nil {
		c.cancel()
	}
}

// trackCall records the exact unique destination before the message is sent.
func (c *busClient) trackCall(msg *dbus.Message) {
	if msg.Type != dbus.TypeMethodCall || msg.Flags&dbus.FlagNoReplyExpected != 0 {
		return
	}
	destination, ok := msg.Headers[dbus.FieldDestination].Value().(string)
	if !ok || destination == "" {
		return
	}
	c.mu.Lock()
	c.callSenders[msg.Serial()] = destination
	c.mu.Unlock()
}

// verifyReply rejects a reply from any connection other than the pinned
// destination. An unknown message type is outside Godbus's dispatch switch,
// so the spoof is ignored without disturbing serial number tracking; a later
// genuine reply can still complete the call.
func (c *busClient) verifyReply(msg *dbus.Message) {
	if msg.Type != dbus.TypeMethodReply && msg.Type != dbus.TypeError {
		return
	}
	serial, ok := msg.Headers[dbus.FieldReplySerial].Value().(uint32)
	if !ok {
		return
	}
	c.mu.Lock()
	expected, tracked := c.callSenders[serial]
	c.mu.Unlock()
	sender, _ := msg.Headers[dbus.FieldSender].Value().(string)
	if !tracked || sender == "" || sender != expected {
		msg.Type = dbus.Type(0)
		return
	}
	c.forget(serial)
}

func (c *busClient) forget(serial uint32) {
	c.mu.Lock()
	delete(c.callSenders, serial)
	c.mu.Unlock()
}

func (c *busClient) call(
	ctx context.Context,
	destination string,
	path dbus.ObjectPath,
	iface string,
	method string,
	args []any,
	reply ...any,
) error {
	if ctx == nil {
		return fmt.Errorf("desktop: %s call has a nil context", method)
	}
	if c == nil || c.conn == nil {
		return fmt.Errorf("desktop: %s call has no bus connection", method)
	}
	if destination == "" {
		return fmt.Errorf("desktop: %s call has an empty destination", method)
	}

	msg := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:        dbus.MakeVariant(path),
			dbus.FieldDestination: dbus.MakeVariant(destination),
			dbus.FieldInterface:   dbus.MakeVariant(iface),
			dbus.FieldMember:      dbus.MakeVariant(method),
		},
		Body: args,
	}
	if len(args) != 0 {
		msg.Headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(args...))
	}
	pending := c.conn.SendWithContext(ctx, msg, make(chan *dbus.Call, 1))
	defer c.forget(msg.Serial())

	select {
	case <-ctx.Done():
		pending.ContextCancel()
		return fmt.Errorf("desktop: %s call canceled: %w", method, ctx.Err())
	case result := <-pending.Done:
		if err := result.Store(reply...); err != nil {
			return fmt.Errorf("desktop: %s call failed: %w", method, err)
		}
		return nil
	}
}

// owner resolves the current unique owner and activates name only when it is
// absent. Subsequent calls use that unique name rather than a reusable
// well-known destination.
func (c *busClient) owner(ctx context.Context, name string) (string, error) {
	resolve := func() (string, error) {
		var owner string
		if err := c.call(
			ctx, dbusDestination, dbusPath, dbusInterface, "GetNameOwner",
			[]any{name}, &owner,
		); err != nil {
			return "", fmt.Errorf("desktop: resolve %s owner: %w", name, err)
		}
		if len(owner) < 2 || !strings.HasPrefix(owner, ":") {
			return "", fmt.Errorf("desktop: resolve %s returned invalid unique owner %q", name, owner)
		}
		return owner, nil
	}

	owner, err := resolve()
	if err == nil {
		return owner, nil
	}
	if ctx.Err() != nil {
		return "", err
	}
	var startResult uint32
	if err := c.call(
		ctx, dbusDestination, dbusPath, dbusInterface, "StartServiceByName",
		[]any{name, uint32(0)}, &startResult,
	); err != nil {
		return "", fmt.Errorf("desktop: activate %s: %w", name, err)
	}
	if startResult != 1 && startResult != 2 {
		return "", fmt.Errorf("desktop: activate %s returned status %d", name, startResult)
	}
	return resolve()
}

func (c *busClient) addMatch(ctx context.Context, options ...dbus.MatchOption) error {
	if err := c.conn.AddMatchSignalContext(ctx, options...); err != nil {
		return fmt.Errorf("desktop: add D-Bus signal match: %w", err)
	}
	return nil
}
