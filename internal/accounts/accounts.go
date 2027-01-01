//go:build linux

// Package accounts discovers presentable Accounts Service users. It does not
// authenticate users or depend on the sessions package.
package accounts

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

const (
	maxAccounts         = 64
	discoveryTimeout    = 3 * time.Second
	iconCache           = "/var/lib/AccountsService/icons"
	maxIconBytes        = 256 * 1024
	maxIconDimension    = 256
	accountsDestination = "org.freedesktop.Accounts"
	accountsPath        = dbus.ObjectPath("/org/freedesktop/Accounts")
	accountsInterface   = "org.freedesktop.Accounts"
	userInterface       = "org.freedesktop.Accounts.User"
)

var (
	errUnsafeIcon = errors.New("accounts: unsafe icon path or file")
	pngHeader     = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
)

// Account is a presentable user. Picture contains validated PNG bytes, not a
// path or a data URL, and is empty when no safe icon is available.
type Account struct {
	Username string
	Name     string
	Picture  []byte
}

type record struct {
	username string
	name     string
	system   bool
	locked   bool
	iconFile string
}

type connection interface {
	Object(dest string, path dbus.ObjectPath) dbus.BusObject
	Close() error
}

type connectResult struct {
	connection connection
	err        error
}

type trustCheck func(path string, stat *unix.Stat_t) bool

type discoverer struct {
	connect func(context.Context) (connection, error)
	cache   string
	trust   trustCheck
	timeout time.Duration
	picture func(string) []byte
}

func newDiscoverer() *discoverer {
	d := &discoverer{
		connect: func(ctx context.Context) (connection, error) {
			conn, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
			if err != nil {
				return nil, err
			}
			return conn, nil
		},
		cache:   iconCache,
		trust:   rootTrusted,
		timeout: discoveryTimeout,
	}
	d.picture = d.cachePicture
	return d
}

// Discover returns at most 64 deterministic accounts. The caller's context and
// an overall three-second deadline bound connection, method calls, and reads.
// Discovery fails soft with no accounts rather than partial results on timeout.
func Discover(ctx context.Context) []Account {
	if ctx == nil {
		return nil
	}
	return newDiscoverer().discover(ctx)
}

// ValidUsername reports whether username has the same bounded, control-free
// form accepted by the Rust greeter. Length is measured in UTF-8 bytes.
func ValidUsername(username string) bool {
	return username != "" && len(username) <= 256 && utf8.ValidString(username) &&
		!strings.ContainsFunc(username, unicode.IsControl)
}

func validName(name string) bool {
	return len(name) <= 256 && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func rootTrusted(_ string, stat *unix.Stat_t) bool {
	return stat.Uid == 0 && stat.Mode&0o022 == 0
}

func (d *discoverer) discover(ctx context.Context) []Account {
	if ctx == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	if ctx.Err() != nil {
		return nil
	}

	conn, err := d.connectContext(ctx)
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()

	manager := conn.Object(accountsDestination, accountsPath)
	call := manager.CallWithContext(ctx, accountsInterface+".ListCachedUsers", 0)
	if call == nil || call.Err != nil {
		return nil
	}
	var paths []dbus.ObjectPath
	if err := call.Store(&paths); err != nil {
		return nil
	}
	for _, path := range paths {
		if !path.IsValid() {
			return nil
		}
	}

	accounts := d.collect(ctx, paths, func(ctx context.Context, path dbus.ObjectPath) (record, bool) {
		return readRecord(ctx, conn.Object(accountsDestination, path))
	})
	if ctx.Err() != nil {
		return nil
	}
	return accounts
}

// connectContext bounds even a connector that does not honor its context. A
// connection that arrives after cancellation is closed by the cleanup waiter.
func (d *discoverer) connectContext(ctx context.Context) (connection, error) {
	result := make(chan connectResult, 1)
	go func() {
		conn, err := d.connect(ctx)
		result <- connectResult{connection: conn, err: err}
	}()

	select {
	case <-ctx.Done():
		go func() {
			result := <-result
			if result.connection != nil {
				_ = result.connection.Close()
			}
		}()
		return nil, ctx.Err()
	case result := <-result:
		if ctx.Err() != nil {
			if result.connection != nil {
				_ = result.connection.Close()
			}
			return nil, ctx.Err()
		}
		if result.err != nil {
			return nil, result.err
		}
		if result.connection == nil {
			return nil, errors.New("accounts: connector returned no connection")
		}
		return result.connection, nil
	}
}

func readRecord(ctx context.Context, object dbus.BusObject) (record, bool) {
	username, err := stringProperty(ctx, object, "UserName")
	if err != nil {
		return record{}, false
	}
	name, err := stringProperty(ctx, object, "RealName")
	if err != nil {
		return record{}, false
	}
	system, err := boolProperty(ctx, object, "SystemAccount")
	if err != nil {
		return record{}, false
	}
	locked, err := boolProperty(ctx, object, "Locked")
	if err != nil {
		return record{}, false
	}
	iconFile, err := stringProperty(ctx, object, "IconFile")
	if err != nil {
		// An absent or unsupported icon never discards an otherwise valid user.
		iconFile = ""
	}
	return record{username: username, name: name, system: system, locked: locked, iconFile: iconFile}, true
}

func property(ctx context.Context, object dbus.BusObject, name string) (any, error) {
	call := object.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, userInterface, name)
	if call == nil {
		return nil, errors.New("accounts: property call returned no result")
	}
	if call.Err != nil {
		return nil, call.Err
	}
	var value dbus.Variant
	if err := call.Store(&value); err != nil {
		return nil, fmt.Errorf("accounts: decode property %s: %w", name, err)
	}
	return value.Value(), nil
}

func stringProperty(ctx context.Context, object dbus.BusObject, name string) (string, error) {
	value, err := property(ctx, object, name)
	if err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("accounts: property %s is not a string", name)
	}
	return text, nil
}

func boolProperty(ctx context.Context, object dbus.BusObject, name string) (bool, error) {
	value, err := property(ctx, object, name)
	if err != nil {
		return false, err
	}
	boolean, ok := value.(bool)
	if !ok {
		return false, fmt.Errorf("accounts: property %s is not boolean", name)
	}
	return boolean, nil
}

func (d *discoverer) collect(
	ctx context.Context,
	paths []dbus.ObjectPath,
	read func(context.Context, dbus.ObjectPath) (record, bool),
) []Account {
	records := make([]record, 0, min(maxAccounts, len(paths)))
	for _, path := range paths[:min(maxAccounts, len(paths))] {
		if ctx.Err() != nil {
			return nil
		}
		record, ok := read(ctx, path)
		if !ok || record.system || record.locked || !ValidUsername(record.username) ||
			!validName(record.name) {
			continue
		}
		if strings.TrimSpace(record.name) == "" {
			record.name = record.username
		}
		records = append(records, record)
	}

	slices.SortStableFunc(records, func(a, b record) int {
		return cmp.Or(strings.Compare(a.username, b.username), strings.Compare(a.name, b.name))
	})
	records = slices.CompactFunc(records, func(a, b record) bool {
		return a.username == b.username
	})

	accounts := make([]Account, 0, len(records))
	for index, record := range records {
		if ctx.Err() != nil {
			return nil
		}
		account := Account{Username: record.username, Name: record.name}
		if index < 5 {
			account.Picture = d.picture(record.iconFile)
		}
		accounts = append(accounts, account)
	}
	return accounts
}

func (d *discoverer) cachePicture(path string) []byte {
	fd, err := openIcon(d.cache, path, d.trust)
	if err != nil {
		return nil
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&0o170000 != 0o100000 || stat.Size > maxIconBytes {
		_ = unix.Close(fd)
		return nil
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		_ = unix.Close(fd)
		return nil
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, maxIconBytes+1))
	if err != nil || len(data) > maxIconBytes {
		return nil
	}
	picture, ok := safePNG(data)
	if !ok {
		return nil
	}
	return picture
}

// openIcon walks every component relative to descriptors. O_NOFOLLOW rejects
// every symlink, including trusted-looking ancestors and the final leaf.
func openIcon(cache, path string, trust trustCheck) (result int, err error) {
	if !validIconPath(cache, path) {
		return -1, errUnsafeIcon
	}

	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("accounts: open icon root: %w", err)
	}
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}()

	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return -1, fmt.Errorf("accounts: stat icon root: %w", err)
	}
	if !trust("/", &stat) {
		return -1, errUnsafeIcon
	}

	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	current := ""
	for index, part := range parts {
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if index < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, openErr := unix.Openat(fd, part, flags, 0)
		if openErr != nil {
			return -1, fmt.Errorf("accounts: open icon component: %w", openErr)
		}
		if err := unix.Fstat(next, &stat); err != nil {
			_ = unix.Close(next)
			return -1, fmt.Errorf("accounts: stat icon component: %w", err)
		}
		current += "/" + part
		if !trust(current, &stat) {
			_ = unix.Close(next)
			return -1, errUnsafeIcon
		}
		_ = unix.Close(fd)
		fd = next
	}

	result = fd
	fd = -1
	return result, nil
}

func validIconPath(cache, path string) bool {
	if !filepath.IsAbs(cache) || filepath.Clean(cache) != cache || !filepath.IsAbs(path) ||
		filepath.Clean(path) != path {
		return false
	}
	prefix := cache + string(filepath.Separator)
	if cache == string(filepath.Separator) {
		prefix = cache
	}
	name, ok := strings.CutPrefix(path, prefix)
	return ok && name != "" && name != "." && name != ".." &&
		!strings.ContainsRune(name, filepath.Separator)
}

// safePNG checks untrusted dimensions before decoding and verifies the full
// image, including chunk CRCs. Decoding can therefore allocate no more than a
// 256 by 256 image and the input is capped at 256 KiB.
func safePNG(data []byte) ([]byte, bool) {
	if len(data) < 33 || len(data) > maxIconBytes || !bytes.Equal(data[:16], pngHeader) {
		return nil, false
	}
	width := binary.BigEndian.Uint32(data[16:20])
	height := binary.BigEndian.Uint32(data[20:24])
	if width < 1 || width > maxIconDimension || height < 1 || height > maxIconDimension {
		return nil, false
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != int(width) || config.Height != int(height) {
		return nil, false
	}
	image, err := png.Decode(bytes.NewReader(data))
	if err != nil || image.Bounds().Dx() != config.Width || image.Bounds().Dy() != config.Height {
		return nil, false
	}
	return data, true
}
