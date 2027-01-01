// Package themeclient provides access to the privileged theme service.
package themeclient

import (
	"context"
	"fmt"

	"github.com/godbus/dbus/v5"
)

const (
	service = "org.waylight.Theme1"
	path    = dbus.ObjectPath("/org/waylight/Theme1")
	iface   = "org.waylight.Theme1"
)

// Install requests authorization before invoking download. The connection is
// retained across both calls because the authorization ticket is sender-bound.
func Install(ctx context.Context, name string, download func(context.Context) (map[string][]byte, error)) error {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return fmt.Errorf("connect to system bus: %w", err)
	}
	defer conn.Close()
	obj := conn.Object(service, path)
	var ticket string
	if err := obj.CallWithContext(ctx, iface+".AuthorizeInstall", 0, name).Store(&ticket); err != nil {
		return fmt.Errorf("authorize theme installation: %w", err)
	}
	if download == nil {
		return fmt.Errorf("download theme: no download function")
	}
	files, err := download(ctx)
	if err != nil {
		return fmt.Errorf("download theme: %w", err)
	}
	if err := obj.CallWithContext(ctx, iface+".Install", 0, name, ticket, files).Err; err != nil {
		return fmt.Errorf("install theme: %w", err)
	}
	return nil
}

// Apply requests a system-wide theme selection.
func Apply(ctx context.Context, name, palette string) error {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return fmt.Errorf("connect to system bus: %w", err)
	}
	defer conn.Close()
	if err := conn.Object(service, path).CallWithContext(ctx, iface+".Apply", 0, name, palette).Err; err != nil {
		return fmt.Errorf("apply theme: %w", err)
	}
	return nil
}
