// waylight-themed installs validated themes and changes the system greeter selection.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/metalgrid/waylight/internal/sessions"
	"github.com/metalgrid/waylight/internal/themes"
	"golang.org/x/sys/unix"
)

const (
	busName        = "org.waylight.Theme1"
	busPath        = dbus.ObjectPath("/org/waylight/Theme1")
	configDir      = "/etc/waylight"
	ticketLifetime = 5 * time.Minute
)

type ticket struct {
	sender  dbus.Sender
	name    string
	expires time.Time
}

type service struct {
	bus       *dbus.Conn
	mu        sync.Mutex
	tickets   map[string]ticket
	applyMu   sync.Mutex
	storeDir  string
	configDir string
}

type subject struct {
	Kind    string
	Details map[string]dbus.Variant
}

type authorization struct {
	Authorized bool
	Challenge  bool
	Details    map[string]string
}

func (s *service) authorize(sender dbus.Sender, action string) error {
	if !strings.HasPrefix(string(sender), ":") {
		return errors.New("invalid sender")
	}
	var result authorization
	call := s.bus.Object("org.freedesktop.PolicyKit1", "/org/freedesktop/PolicyKit1/Authority").Call(
		"org.freedesktop.PolicyKit1.Authority.CheckAuthorization", 0,
		subject{"system-bus-name", map[string]dbus.Variant{"name": dbus.MakeVariant(string(sender))}},
		action, map[string]string{}, uint32(1), "")
	if call.Err != nil {
		return fmt.Errorf("polkit: %w", call.Err)
	}
	if err := call.Store(&result); err != nil {
		return fmt.Errorf("polkit response: %w", err)
	}
	if !result.Authorized {
		return errors.New("authorization denied")
	}
	return nil
}

func failure(err error) *dbus.Error {
	return dbus.NewError("org.waylight.Theme1.Error.Failed", []any{err.Error()})
}

func (s *service) AuthorizeInstall(sender dbus.Sender, name string) (string, *dbus.Error) {
	if !themes.ValidName(name) {
		return "", failure(errors.New("invalid theme name"))
	}
	if err := s.authorize(sender, "org.waylight.theme.install"); err != nil {
		return "", failure(err)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", failure(err)
	}
	key := hex.EncodeToString(raw[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, t := range s.tickets {
		if !now.Before(t.expires) {
			delete(s.tickets, k)
		}
	}
	if len(s.tickets) >= 1024 {
		return "", failure(errors.New("too many pending authorizations"))
	}
	s.tickets[key] = ticket{sender, name, now.Add(ticketLifetime)}
	return key, nil
}

func (s *service) Install(sender dbus.Sender, name, key string, files map[string][]byte) *dbus.Error {
	s.mu.Lock()
	t, ok := s.tickets[key]
	// Only the bound sender can consume a ticket, including on invalid attempts.
	if ok && t.sender == sender {
		delete(s.tickets, key)
	}
	s.mu.Unlock()
	if !ok || t.sender != sender || t.name != name || !time.Now().Before(t.expires) {
		return failure(errors.New("invalid or expired ticket"))
	}
	if !themes.ValidName(name) {
		return failure(errors.New("invalid theme name"))
	}
	if err := themes.Validate(files); err != nil {
		return failure(fmt.Errorf("invalid theme: %w", err))
	}
	if err := s.install(name, files); err != nil {
		return failure(err)
	}
	return nil
}

// trustedDir rejects symlinks and directories writable by non-root users.
func trustedDir(path string) error {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return errors.New("directory is not absolute")
	}
	current := "/"
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		if err := os.Mkdir(current, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("untrusted directory %s", current)
		}
	}
	return nil
}

func (s *service) install(name string, files map[string][]byte) error {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if name == "prism" {
		return errors.New("theme name is already installed")
	}
	_, roots := themes.Roots(true)
	for _, root := range append(roots, s.storeDir) {
		path := filepath.Join(root, "waylight", "themes", name)
		if root == s.storeDir {
			path = filepath.Join(root, name)
		}
		if _, err := os.Lstat(path); err == nil {
			return errors.New("theme name is already installed or shadowed")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := trustedDir(s.storeDir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(s.storeDir, ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for name, data := range files {
		// Validate is the primary policy; do not allow paths even if it changes.
		if name != filepath.Base(name) || name == "." || name == ".." {
			return errors.New("invalid file name")
		}
		f, err := os.OpenFile(filepath.Join(tmp, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(data)
		if writeErr == nil {
			writeErr = f.Sync()
		}
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if err := os.Chmod(tmp, 0755); err != nil {
		return err
	}
	if err := syncDir(tmp); err != nil {
		return err
	}
	if err := unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, filepath.Join(s.storeDir, name), unix.RENAME_NOREPLACE); err != nil {
		return fmt.Errorf("install theme: %w", err)
	}
	return syncDir(s.storeDir)
}

func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (s *service) Apply(sender dbus.Sender, name, palette string) *dbus.Error {
	if !themes.ValidName(name) || (palette != "" && palette != "light" && palette != "dark") {
		return failure(errors.New("invalid theme or palette"))
	}
	if err := s.authorize(sender, "org.waylight.theme.apply"); err != nil {
		return failure(err)
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	found := false
	for _, theme := range themes.Installed(true) {
		if theme.Name == name {
			found = true
			if theme.Dir != "" {
				if err := validateInstalled(theme.Dir); err != nil {
					return failure(err)
				}
			}
			break
		}
	}
	if !found {
		return failure(errors.New("theme is not installed"))
	}
	if err := s.writeConfig(name, palette); err != nil {
		return failure(err)
	}
	return nil
}

// validateInstalled checks every file the greeter may read before selecting it.
func validateInstalled(dir string) error {
	if !sessions.Trusted(dir) {
		return errors.New("untrusted theme directory")
	}
	files := make(map[string][]byte)
	for _, name := range []string{"base.css", "dark.css", "light.css", "wallpaper.png", "wallpaper.jpg"} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) && strings.HasPrefix(name, "wallpaper.") {
			continue
		}
		if err != nil {
			return err
		}
		limit := int64(themes.MaxCSS)
		if strings.HasPrefix(name, "wallpaper.") {
			limit = themes.MaxWallpaper
		}
		if !info.Mode().IsRegular() || info.Size() > limit || !sessions.Trusted(path) {
			return fmt.Errorf("untrusted or oversized theme file %s", name)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
		closeErr := f.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if int64(len(data)) > limit {
			return fmt.Errorf("oversized theme file %s", name)
		}
		files[name] = data
	}
	if err := themes.Validate(files); err != nil {
		return fmt.Errorf("invalid installed theme: %w", err)
	}
	return nil
}

func (s *service) writeConfig(name, palette string) error {
	if err := trustedDir(s.configDir); err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Theme   string `json:"theme"`
		Palette string `json:"palette"`
	}{name, palette})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.configDir, ".weld-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0644); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), filepath.Join(s.configDir, "weld.json")); err != nil {
		return err
	}
	return syncDir(s.configDir)
}

func main() {
	if os.Geteuid() != 0 {
		log.Fatal("waylight-themed: must run as root")
	}
	bus, err := dbus.SystemBus()
	if err != nil {
		log.Fatal(err)
	}
	defer bus.Close()
	s := &service{bus: bus, tickets: make(map[string]ticket), storeDir: themes.Store, configDir: configDir}
	if err := bus.Export(s, busPath, busName); err != nil {
		log.Fatal(err)
	}
	reply, err := bus.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil {
		log.Fatal(err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		log.Fatal("waylight-themed: bus name already owned")
	}
	<-bus.Context().Done()
}
