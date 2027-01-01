package desktop

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type observedMethodCall struct {
	sender dbus.Sender
	serial uint32
}

type replyService struct {
	calls   chan observedMethodCall
	release chan struct{}
}

func (s *replyService) Value(sender dbus.Sender, msg dbus.Message) (string, *dbus.Error) {
	s.calls <- observedMethodCall{sender: sender, serial: msg.Serial()}
	<-s.release
	return "genuine", nil
}

func TestBusClientRejectsSpoofedMethodReply(t *testing.T) {
	address := startPrivateBus(t)
	serviceConn := connectPrivate(t, address)
	service := &replyService{
		calls:   make(chan observedMethodCall, 1),
		release: make(chan struct{}),
	}
	exportPrivate(t, serviceConn, service, "/test/Reply", "test.Reply")
	ownPrivateName(t, serviceConn, "test.ReplyService")
	rogue := connectPrivate(t, address)

	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(service.release) }) }
	t.Cleanup(unblock)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client, err := dialSystemBus(ctx, ctx)
	if err != nil {
		t.Fatalf("dial private bus: %v", err)
	}
	defer client.close()
	owner, err := client.owner(ctx, "test.ReplyService")
	if err != nil {
		t.Fatalf("resolve private service owner: %v", err)
	}

	type callResult struct {
		value string
		err   error
	}
	results := make(chan callResult, 1)
	go func() {
		var value string
		err := client.call(ctx, owner, "/test/Reply", "test.Reply", "Value", nil, &value)
		results <- callResult{value: value, err: err}
	}()

	var observed observedMethodCall
	select {
	case observed = <-service.calls:
	case <-time.After(5 * time.Second):
		t.Fatal("private service did not receive method call")
	}
	spoof := &dbus.Message{
		Type: dbus.TypeMethodReply,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldDestination: dbus.MakeVariant(string(observed.sender)),
			dbus.FieldReplySerial: dbus.MakeVariant(observed.serial),
			dbus.FieldSignature:   dbus.MakeVariant(dbus.SignatureOf("spoof")),
		},
		Body: []any{"spoof"},
	}
	rogue.Send(spoof, make(chan *dbus.Call, 1))

	// A reply with the right serial but the wrong unique sender must not
	// complete the call. The genuine service reply is held back until later.
	select {
	case result := <-results:
		t.Fatalf("call completed from spoofed reply: %+v", result)
	case <-time.After(150 * time.Millisecond):
	}
	unblock()
	select {
	case result := <-results:
		if result.err != nil {
			t.Fatalf("genuine reply failed: %v", result.err)
		}
		if result.value != "genuine" {
			t.Fatalf("call value = %q, want genuine", result.value)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("genuine reply did not complete the call")
	}
}
