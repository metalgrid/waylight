//go:build linux

package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSaveLoadRoundTripAndValidation(t *testing.T) {
	dir := privateDir(t)
	if err := Save(dir, "weston.desktop", "sample"); err != nil {
		t.Fatal(err)
	}
	assertLoaded(t, dir, "weston.desktop", "sample")
	for _, name := range []string{"session", "username"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %o, want 600", name, info.Mode().Perm())
		}
		var stat unix.Stat_t
		if err := unix.Stat(path, &stat); err != nil {
			t.Fatal(err)
		}
		if stat.Nlink != 1 {
			t.Errorf("%s has %d links, want 1", name, stat.Nlink)
		}
	}

	if err := Save(dir, "hyprland.desktop", "مستخدم"); err != nil {
		t.Fatal(err)
	}
	assertLoaded(t, dir, "hyprland.desktop", "مستخدم")
	maximumUsername := strings.Repeat("a", 256)
	maximumSession := strings.Repeat("a", 247) + ".desktop"
	if err := Save(dir, maximumSession, maximumUsername); err != nil {
		t.Fatal(err)
	}
	assertLoaded(t, dir, maximumSession, maximumUsername)

	invalid := []struct {
		session  string
		username string
	}{
		{"", "sample"},
		{"../x.desktop", "sample"},
		{"x.desktop", ""},
		{"x.desktop", "bad\nname"},
		{"x.desktop", "bad\x00name"},
		{"x.desktop", strings.Repeat("a", 257)},
		{strings.Repeat("a", 248) + ".desktop", "sample"},
		{"x.desktop", string([]byte{0xff})},
	}
	for _, test := range invalid {
		if err := Save(dir, test.session, test.username); err == nil || !strings.Contains(err.Error(), "state:") {
			t.Errorf("Save(%q, %q) error = %v", test.session, test.username, err)
		}
		assertLoaded(t, dir, maximumSession, maximumUsername)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name() != "session" || entries[1].Name() != "username" {
		t.Errorf("temporary files remain after saves: %#v", entries)
	}
}

func TestLoadRejectsMalformedValuesAndFailsSoftIndependently(t *testing.T) {
	tests := []struct {
		name  string
		file  string
		data  []byte
		valid string
	}{
		{"oversized username", "username", []byte(strings.Repeat("a", 1024*1024)), "weston.desktop"},
		{"invalid UTF-8", "username", []byte{0xff}, "weston.desktop"},
		{"valid username prefix", "username", []byte(strings.Repeat("a", 256) + "X"), "weston.desktop"},
		{"invalid session", "session", []byte(strings.Repeat("a", 248) + ".desktopX"), "sample"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := privateDir(t)
			other := "username"
			if test.file == "username" {
				other = "session"
			}
			writePrivateFile(t, filepath.Join(dir, other), []byte(test.valid), 0o600)
			writePrivateFile(t, filepath.Join(dir, test.file), test.data, 0o600)
			session, username := Load(dir)
			if test.file == "username" {
				if session != test.valid || username != "" {
					t.Fatalf("Load = %q, %q; want %q, empty", session, username, test.valid)
				}
			} else if session != "" || username != test.valid {
				t.Fatalf("Load = %q, %q; want empty, %q", session, username, test.valid)
			}
		})
	}
}

func TestUnsafePreferenceFilesAreRejected(t *testing.T) {
	targets := []string{"session", "username"}
	kinds := []string{"writable", "hardlink", "symlink", "fifo"}
	for _, target := range targets {
		for _, kind := range kinds {
			t.Run(target+"/"+kind, func(t *testing.T) {
				dir := privateDir(t)
				path := filepath.Join(dir, target)
				switch kind {
				case "writable":
					writePrivateFile(t, path, []byte("sample"), 0o644)
				case "hardlink":
					writePrivateFile(t, path, []byte("sample"), 0o600)
					if err := os.Link(path, filepath.Join(dir, "hardlink")); err != nil {
						t.Fatal(err)
					}
				case "symlink":
					if err := os.Symlink("elsewhere", path); err != nil {
						t.Fatal(err)
					}
				case "fifo":
					if err := unix.Mkfifo(path, 0o600); err != nil {
						t.Fatal(err)
					}
				}

				session, username := Load(dir)
				if session != "" || username != "" {
					t.Errorf("Load accepted unsafe %s: %q, %q", target, session, username)
				}
				if err := Save(dir, "weston.desktop", "sample"); err == nil || !strings.Contains(err.Error(), "state:") {
					t.Errorf("Save accepted unsafe %s: %v", target, err)
				}
				if _, err := os.Lstat(filepath.Join(dir, "elsewhere")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("unsafe save created a symlink target: %v", err)
				}
			})
		}
	}
}

func TestPrivateDirectoryAndTemporaryPathProtections(t *testing.T) {
	t.Run("relative and traversal", func(t *testing.T) {
		for _, dir := range []string{"relative", "private/../state"} {
			if session, username := Load(dir); session != "" || username != "" {
				t.Errorf("Load(%q) = %q, %q", dir, session, username)
			}
			if err := Save(dir, "weston.desktop", "sample"); !errors.Is(err, errDenied) {
				t.Errorf("Save(%q) error = %v", dir, err)
			}
		}
	})

	t.Run("directory symlink", func(t *testing.T) {
		dir := privateDir(t)
		alias := filepath.Join(filepath.Dir(dir), "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Fatal(err)
		}
		if session, username := Load(alias); session != "" || username != "" {
			t.Fatalf("Load through symlink = %q, %q", session, username)
		}
		if err := Save(alias, "weston.desktop", "sample"); err == nil || !strings.Contains(err.Error(), "state:") {
			t.Fatalf("Save through symlink error = %v", err)
		}
	})

	t.Run("writable final directory", func(t *testing.T) {
		dir := privateDir(t)
		if err := Save(dir, "weston.desktop", "sample"); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		if session, username := Load(dir); session != "" || username != "" {
			t.Fatalf("Load in writable directory = %q, %q", session, username)
		}
		if err := Save(dir, "weston.desktop", "sample"); !errors.Is(err, errDenied) {
			t.Fatalf("Save in writable directory error = %v", err)
		}
	})

	t.Run("writable ancestor", func(t *testing.T) {
		root := t.TempDir()
		parent := filepath.Join(root, "parent")
		if err := os.Mkdir(parent, 0o770); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(parent, 0o770); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(parent, "state")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := Save(dir, "weston.desktop", "sample"); !errors.Is(err, errDenied) {
			t.Fatalf("Save beneath writable ancestor error = %v", err)
		}
	})

	t.Run("temporary symlink", func(t *testing.T) {
		dir := privateDir(t)
		temporary := filepath.Join(dir, fmt.Sprintf(".username-%d", os.Getpid()))
		if err := os.Symlink("elsewhere", temporary); err != nil {
			t.Fatal(err)
		}
		if err := Save(dir, "weston.desktop", "sample"); err == nil {
			t.Fatal("Save followed a temporary symlink")
		}
		if _, err := os.Lstat(filepath.Join(dir, "elsewhere")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary symlink target was created: %v", err)
		}
		if err := os.Remove(temporary); err != nil {
			t.Fatal(err)
		}
		if err := Save(dir, "weston.desktop", "sample"); err != nil {
			t.Fatal(err)
		}
		assertLoaded(t, dir, "weston.desktop", "sample")
	})
}

func TestSaveAttemptsUsernameWhenSessionFails(t *testing.T) {
	dir := privateDir(t)
	if err := os.Symlink("elsewhere", filepath.Join(dir, "session")); err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, "weston.desktop", "sample"); err == nil {
		t.Fatal("Save accepted an unsafe session file")
	}
	session, username := Load(dir)
	if session != "" || username != "sample" {
		t.Fatalf("Load after partial failure = %q, %q; want empty, sample", session, username)
	}
}

func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writePrivateFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertLoaded(t *testing.T, dir, wantSession, wantUsername string) {
	t.Helper()
	session, username := Load(dir)
	if session != wantSession || username != wantUsername {
		t.Fatalf("Load = %q, %q; want %q, %q", session, username, wantSession, wantUsername)
	}
}
