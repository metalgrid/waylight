//go:build linux

package accounts

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

func TestValidUsername(t *testing.T) {
	valid := []string{"sample", "user name", "مستخدم", strings.Repeat("a", 256)}
	for _, username := range valid {
		if !ValidUsername(username) {
			t.Errorf("ValidUsername(%q) = false", username)
		}
	}
	invalid := []string{
		"",
		strings.Repeat("a", 257),
		"bad\nname",
		"bad\x00name",
		"bad\u0085name",
		string([]byte{0xff}),
	}
	for _, username := range invalid {
		if ValidUsername(username) {
			t.Errorf("ValidUsername(%q) = true", username)
		}
	}
}

func TestDiscoverFiltersSortsDeduplicatesAndBoundsPictures(t *testing.T) {
	picture := testPNG(t, 2, 3)
	paths := make([]dbus.ObjectPath, 0, 14)
	objects := make(map[dbus.ObjectPath]dbus.BusObject)
	add := func(username, name string, system, locked bool, icon string, omitIcon bool) dbus.ObjectPath {
		path := dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/Accounts/User%d", len(paths)))
		paths = append(paths, path)
		values := map[string]any{
			"UserName":      username,
			"RealName":      name,
			"SystemAccount": system,
			"Locked":        locked,
			"IconFile":      icon,
		}
		if omitIcon {
			delete(values, "IconFile")
		}
		objects[path] = userObject(t, values)
		return path
	}

	add("z-user", "", false, false, "z", false)
	add("a-user", "Zed", false, false, "old", false)
	add("a-user", "<b>Literal</b>", false, false, "a", false)
	unavailable := dbus.ObjectPath("/org/freedesktop/Accounts/Unavailable")
	paths = append(paths, unavailable)
	objects[unavailable] = errorObject(errors.New("record unavailable"))
	add("system", "System", true, false, "", false)
	add("locked", "Locked", false, true, "", false)
	add("", "Empty", false, false, "", false)
	add("bad\x00user", "NUL", false, false, "", false)
	add(strings.Repeat("x", 257), "Long", false, false, "", false)
	add("bad-name", "a\nb", false, false, "", false)
	add("long-name", strings.Repeat("x", 257), false, false, "", false)
	add("url", "URL", false, false, "https://example.invalid/icon.png", false)
	add("home", "Home", false, false, "/home/synthetic-user/.face", false)
	add("absent", "", false, false, "good", false)
	add("x-user", "X", false, false, "x", false)
	add("y-user", "Y", false, false, "", true)

	conn := newFakeConnection(objects)
	conn.manager = listObject(t, paths, nil)
	d := fakeDiscoverer(conn)
	var picturePaths []string
	d.picture = func(path string) []byte {
		picturePaths = append(picturePaths, path)
		if path == "good" {
			return picture
		}
		return nil
	}

	accounts := d.discover(t.Context())
	if len(accounts) != 7 {
		t.Fatalf("Discover returned %d accounts, want 7: %#v", len(accounts), accounts)
	}
	wantUsernames := []string{"a-user", "absent", "home", "url", "x-user", "y-user", "z-user"}
	wantNames := []string{"<b>Literal</b>", "absent", "Home", "URL", "X", "Y", "z-user"}
	for index, account := range accounts {
		if account.Username != wantUsernames[index] || account.Name != wantNames[index] {
			t.Errorf("account %d = %#v, want username %q and name %q", index, account, wantUsernames[index], wantNames[index])
		}
	}
	if !bytes.Equal(accounts[1].Picture, picture) {
		t.Error("validated icon was not returned as raw PNG bytes")
	}
	for index, account := range accounts {
		if index != 1 && len(account.Picture) != 0 {
			t.Errorf("account %q has an unexpected picture", account.Username)
		}
	}
	wantPicturePaths := []string{"a", "good", "/home/synthetic-user/.face", "https://example.invalid/icon.png", "x"}
	if strings.Join(picturePaths, "|") != strings.Join(wantPicturePaths, "|") {
		t.Errorf("picture reads = %q, want %q", picturePaths, wantPicturePaths)
	}
	assertClosed(t, conn)
}

func TestCollectCapsReadsAt64Accounts(t *testing.T) {
	paths := make([]dbus.ObjectPath, maxAccounts+10)
	for index := range paths {
		paths[index] = dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/Accounts/User%d", index))
	}
	d := &discoverer{picture: func(string) []byte { return nil }}
	reads := 0
	accounts := d.collect(t.Context(), paths, func(_ context.Context, path dbus.ObjectPath) (record, bool) {
		reads++
		return record{username: fmt.Sprintf("user-%02d", reads), name: "Demo"}, true
	})
	if reads != maxAccounts || len(accounts) != maxAccounts {
		t.Fatalf("reads = %d and accounts = %d, want %d", reads, len(accounts), maxAccounts)
	}
}

func TestDiscoverBoundsStalledConnectAndRecord(t *testing.T) {
	t.Run("connect", func(t *testing.T) {
		conn := newFakeConnection(nil)
		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		defer unblock()

		d := fakeDiscoverer(conn)
		d.timeout = 20 * time.Millisecond
		d.connect = func(context.Context) (connection, error) {
			close(started)
			<-release
			return conn, nil
		}
		done := make(chan []Account, 1)
		go func() { done <- d.discover(t.Context()) }()
		<-started
		select {
		case accounts := <-done:
			if len(accounts) != 0 {
				t.Fatalf("stalled connect returned %#v", accounts)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatal("stalled connect escaped the discovery deadline")
		}
		unblock()
		assertClosed(t, conn)
	})

	t.Run("record", func(t *testing.T) {
		path := dbus.ObjectPath("/org/freedesktop/Accounts/User0")
		object := &fakeObject{call: func(ctx context.Context, _ string, _ dbus.Flags, _ ...any) *dbus.Call {
			<-ctx.Done()
			return &dbus.Call{Err: ctx.Err()}
		}}
		conn := newFakeConnection(map[dbus.ObjectPath]dbus.BusObject{path: object})
		conn.manager = listObject(t, []dbus.ObjectPath{path}, nil)
		d := fakeDiscoverer(conn)
		d.timeout = 20 * time.Millisecond
		started := time.Now()
		if accounts := d.discover(t.Context()); len(accounts) != 0 {
			t.Fatalf("stalled record returned %#v", accounts)
		}
		if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
			t.Fatalf("stalled record took %s", elapsed)
		}
	})
}

func TestUnavailableBusReturnsNilConnection(t *testing.T) {
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "missing"))
	conn, err := newDiscoverer().connect(t.Context())
	if err == nil || conn != nil {
		t.Fatal("failed connection must not expose a handle to cleanup")
	}
}

func TestDiscoverHonorsCancellationWithoutConnecting(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if accounts := Discover(ctx); len(accounts) != 0 {
		t.Fatalf("Discover with canceled context returned %#v", accounts)
	}

	called := false
	d := fakeDiscoverer(newFakeConnection(nil))
	d.connect = func(context.Context) (connection, error) {
		called = true
		return nil, errors.New("unexpected connection")
	}
	if accounts := d.discover(ctx); len(accounts) != 0 || called {
		t.Fatalf("canceled discovery returned %#v, connector called = %v", accounts, called)
	}
}

func TestSafePNGBoundsAndFullDecode(t *testing.T) {
	valid := testPNG(t, 1, 1)
	decoded, ok := safePNG(valid)
	if !ok || !bytes.Equal(decoded, valid) {
		t.Fatal("valid PNG was not preserved byte-for-byte")
	}
	if _, ok := safePNG(testPNG(t, maxIconDimension, maxIconDimension)); !ok {
		t.Error("maximum-dimensional PNG was rejected")
	}
	if _, ok := safePNG(testPNG(t, maxIconDimension+1, 1)); ok {
		t.Error("oversized-dimension PNG was accepted")
	}

	invalid := [][]byte{
		[]byte("<svg></svg>"),
		[]byte("GIF89a"),
		valid[:32],
		valid[:40],
		append(bytes.Clone(valid), make([]byte, maxIconBytes+1-len(valid))...),
	}
	corrupt := bytes.Clone(valid)
	corrupt[29] ^= 1
	invalid = append(invalid, corrupt)
	for _, data := range invalid {
		if _, ok := safePNG(data); ok {
			t.Errorf("invalid PNG of length %d was accepted", len(data))
		}
	}
	for _, dimension := range []uint32{0, maxIconDimension + 1, ^uint32(0)} {
		for _, offset := range []int{16, 20} {
			data := pngIHDR(dimension, 1)
			if offset == 20 {
				data = pngIHDR(1, dimension)
			}
			if _, ok := safePNG(data); ok {
				t.Errorf("PNG dimension %d at offset %d was accepted", dimension, offset)
			}
		}
	}
}

func TestCachePictureRejectsUnsafePathsAndFiles(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "icons")
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	valid := testPNG(t, 1, 1)
	writeFixture(t, filepath.Join(cache, "good"), valid, 0o600)
	writeFixture(t, filepath.Join(cache, "writable"), valid, 0o666)
	writeFixture(t, filepath.Join(cache, "unowned"), valid, 0o600)
	writeFixture(t, filepath.Join(cache, "corrupt"), []byte("not a picture"), 0o600)
	writeFixture(t, filepath.Join(cache, "oversized"), make([]byte, maxIconBytes+1), 0o600)
	writeFixture(t, filepath.Join(root, "outside"), valid, 0o600)
	if err := os.Mkdir(filepath.Join(cache, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "outside"), filepath.Join(cache, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("good", filepath.Join(cache, "link")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(cache, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}

	d := &discoverer{cache: cache, trust: fixtureTrust(root, filepath.Join(cache, "unowned"))}
	if picture := d.cachePicture(filepath.Join(cache, "good")); !bytes.Equal(picture, valid) {
		t.Fatal("safe fixture icon was rejected")
	}
	for _, name := range []string{
		"missing", "writable", "unowned", "corrupt", "oversized", "directory", "escape", "link", "fifo", "../outside",
	} {
		if picture := d.cachePicture(filepath.Join(cache, name)); len(picture) != 0 {
			t.Errorf("unsafe icon %q was accepted", name)
		}
	}
	for _, path := range []string{
		filepath.Join(root, "outside"),
		"relative",
		"https://example.invalid/avatar.png",
		filepath.Join(cache, "nested", "good"),
	} {
		if picture := d.cachePicture(path); len(picture) != 0 {
			t.Errorf("out-of-cache icon %q was accepted", path)
		}
	}

	d.trust = func(string, *unix.Stat_t) bool { return false }
	if picture := d.cachePicture(filepath.Join(cache, "good")); len(picture) != 0 {
		t.Error("icon bypassing the trust policy was accepted")
	}

	// Even an allow-all policy cannot make an intermediate symlink acceptable.
	realCache := filepath.Join(root, "real-icons")
	if err := os.Mkdir(realCache, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(realCache, "good"), valid, 0o600)
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(realCache, alias); err != nil {
		t.Fatal(err)
	}
	linked := &discoverer{cache: alias, trust: func(string, *unix.Stat_t) bool { return true }}
	if picture := linked.cachePicture(filepath.Join(alias, "good")); len(picture) != 0 {
		t.Error("icon beneath an intermediate symlink was accepted")
	}

	if os.Geteuid() != 0 {
		var stat unix.Stat_t
		if err := unix.Stat(filepath.Join(cache, "good"), &stat); err != nil {
			t.Fatal(err)
		}
		if rootTrusted("fixture", &stat) {
			t.Error("production root policy trusted a user-owned fixture")
		}
	}
	if err := os.Chmod(cache, 0o777); err != nil {
		t.Fatal(err)
	}
	d.trust = fixtureTrust(root, filepath.Join(cache, "unowned"))
	if picture := d.cachePicture(filepath.Join(cache, "good")); len(picture) != 0 {
		t.Error("icon in a group/world-writable cache was accepted")
	}
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func pngIHDR(width, height uint32) []byte {
	data := make([]byte, 33)
	copy(data, pngHeader)
	binary.BigEndian.PutUint32(data[16:20], width)
	binary.BigEndian.PutUint32(data[20:24], height)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	return data
}

func writeFixture(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func fixtureTrust(root, denied string) trustCheck {
	uid := uint32(os.Geteuid())
	return func(path string, stat *unix.Stat_t) bool {
		if path != root && !strings.HasPrefix(path, root+"/") {
			// Real test-runner ancestors are outside this modeled root policy.
			return true
		}
		return path != denied && stat.Uid == uid && stat.Mode&0o022 == 0
	}
}

type fakeObject struct {
	dbus.BusObject
	call func(context.Context, string, dbus.Flags, ...any) *dbus.Call
}

func (o *fakeObject) CallWithContext(
	ctx context.Context,
	method string,
	flags dbus.Flags,
	args ...any,
) *dbus.Call {
	return o.call(ctx, method, flags, args...)
}

type fakeConnection struct {
	manager   dbus.BusObject
	objects   map[dbus.ObjectPath]dbus.BusObject
	closeOnce sync.Once
	closed    chan struct{}
}

func newFakeConnection(objects map[dbus.ObjectPath]dbus.BusObject) *fakeConnection {
	return &fakeConnection{objects: objects, closed: make(chan struct{})}
}

func (c *fakeConnection) Object(_ string, path dbus.ObjectPath) dbus.BusObject {
	if path == accountsPath {
		return c.manager
	}
	return c.objects[path]
}

func (c *fakeConnection) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func assertClosed(t *testing.T, conn *fakeConnection) {
	t.Helper()
	select {
	case <-conn.closed:
	case <-time.After(time.Second):
		t.Fatal("D-Bus connection was not closed")
	}
}

func fakeDiscoverer(conn connection) *discoverer {
	d := &discoverer{
		connect: func(context.Context) (connection, error) { return conn, nil },
		cache:   "/unused",
		trust:   rootTrusted,
		timeout: time.Second,
	}
	d.picture = func(string) []byte { return nil }
	return d
}

func listObject(t *testing.T, paths []dbus.ObjectPath, err error) dbus.BusObject {
	t.Helper()
	return &fakeObject{call: func(_ context.Context, method string, _ dbus.Flags, args ...any) *dbus.Call {
		if method != accountsInterface+".ListCachedUsers" || len(args) != 0 {
			t.Errorf("unexpected manager call %q with %#v", method, args)
		}
		if err != nil {
			return &dbus.Call{Err: err}
		}
		return &dbus.Call{Body: []any{paths}}
	}}
}

func userObject(t *testing.T, values map[string]any) dbus.BusObject {
	t.Helper()
	return &fakeObject{call: func(_ context.Context, method string, _ dbus.Flags, args ...any) *dbus.Call {
		if method != "org.freedesktop.DBus.Properties.Get" || len(args) != 2 || args[0] != userInterface {
			t.Errorf("unexpected property call %q with %#v", method, args)
			return &dbus.Call{Err: errors.New("unexpected call")}
		}
		name := args[1].(string)
		value, ok := values[name]
		if !ok {
			return &dbus.Call{Err: fmt.Errorf("missing property %s", name)}
		}
		return &dbus.Call{Body: []any{dbus.MakeVariant(value)}}
	}}
}

func errorObject(err error) dbus.BusObject {
	return &fakeObject{call: func(context.Context, string, dbus.Flags, ...any) *dbus.Call {
		return &dbus.Call{Err: err}
	}}
}
