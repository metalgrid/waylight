package desktop

import (
	"context"
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
)

const (
	loginDestination = "org.freedesktop.login1"
	loginPath        = dbus.ObjectPath("/org/freedesktop/login1")
	loginInterface   = "org.freedesktop.login1.Manager"
)

var capabilityMethods = [...]string{"CanSuspend", "CanReboot", "CanPowerOff"}
var powerActions = [...]string{"Suspend", "Reboot", "PowerOff"}

// Capabilities returns the Rust greeter's bit set: suspend, reboot, and power
// off are bits 0, 1, and 2. Only an exact "yes" enables a bit; unavailable
// services and all other answers fail closed. The whole query shares three
// seconds, including connection setup.
func Capabilities(ctx context.Context) uint32 {
	if ctx == nil {
		return 0
	}
	queryCtx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	client, err := dialSystemBus(queryCtx, queryCtx)
	if err != nil {
		return 0
	}
	defer client.close()
	owner, err := client.owner(queryCtx, loginDestination)
	if err != nil {
		return 0
	}

	var capabilities uint32
	for i, method := range capabilityMethods {
		var answer string
		if err := client.call(
			queryCtx, owner, loginPath, loginInterface, method, nil, &answer,
		); err == nil && answer == "yes" {
			capabilities |= uint32(1) << i
		}
	}
	if queryCtx.Err() != nil {
		return 0
	}
	return capabilities
}

// Power requests one of Suspend, Reboot, or PowerOff without interactive
// polkit authorization. Invalid actions and all failures return an error; no
// fallback action is attempted.
func Power(ctx context.Context, index int) error {
	if index < 0 || index >= len(powerActions) {
		return fmt.Errorf("desktop: unsupported power action %d", index)
	}
	if ctx == nil {
		return fmt.Errorf("desktop: power request has a nil context")
	}
	requestCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	client, err := dialSystemBus(requestCtx, requestCtx)
	if err == nil {
		defer client.close()
		var owner string
		owner, err = client.owner(requestCtx, loginDestination)
		if err == nil {
			err = client.call(
				requestCtx, owner, loginPath, loginInterface, powerActions[index],
				[]any{false},
			)
		}
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("desktop: power request timed out; its outcome is unknown: %w", err)
	}
	return fmt.Errorf("desktop: power request failed; no fallback was attempted: %w", err)
}
