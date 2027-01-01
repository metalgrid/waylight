package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func entryWith(values map[string]string) desktopEntry {
	return desktopEntry{groups: map[string]map[string]string{"Desktop Entry": values}}
}

func validEntry() desktopEntry {
	return entryWith(map[string]string{
		"Type": "Application",
		"Name": "test",
		"Exec": "true",
	})
}

func TestExactQuotingAndSubset(t *testing.T) {
	if got, want := quote("a'b $c"), "'a'\\''b $c'"; got != want {
		t.Fatalf("quote() = %q, want %q", got, want)
	}
	got, ok := command("/usr/bin/true a-b c.desktop")
	if !ok || got != "'/usr/bin/true' 'a-b' 'c.desktop'" {
		t.Fatalf("command() = %q, %v", got, ok)
	}
	for _, value := range []string{
		"true 'a b'",
		"true a\\b",
		"true %f",
		"true a;b",
		"true $X",
		"true `id`",
		"true a\x00b",
		"true a\nb",
		"true ~/a",
		"true *",
		"./true",
	} {
		if _, ok := command(value); ok {
			t.Errorf("command(%q) accepted an unsupported word", value)
		}
	}
}

func TestMetadataRejectsUnsupportedEntries(t *testing.T) {
	if _, ok := fromEntry(validEntry(), "test.desktop"); !ok {
		t.Fatal("valid application entry was rejected")
	}
	for _, test := range []struct {
		key   string
		value string
	}{
		{"Type", "Link"},
		{"Hidden", "true"},
		{"NoDisplay", "true"},
		{"Terminal", "true"},
		{"Terminal", "invalid"},
		{"TryExec", "missing-greeter-test-executable"},
		{"Exec", "true %u"},
		{"DesktopNames", "Bad$Name"},
		{"Name", ""},
	} {
		entry := validEntry()
		entry.groups["Desktop Entry"][test.key] = test.value
		if _, ok := fromEntry(entry, "test.desktop"); ok {
			t.Errorf("%s=%q was accepted", test.key, test.value)
		}
	}
}

func TestSessionEnvironmentAndNameBounds(t *testing.T) {
	entry := validEntry()
	entry.groups["Desktop Entry"]["DesktopNames"] = "GNOME;Hyprland;"
	session, ok := fromEntry(entry, "test.desktop")
	if !ok {
		t.Fatal("valid DesktopNames was rejected")
	}
	wantEnv := []string{
		"XDG_SESSION_TYPE=wayland",
		"XDG_SESSION_DESKTOP=test",
		"XDG_CURRENT_DESKTOP=GNOME:Hyprland",
	}
	if strings.Join(session.Env, "\n") != strings.Join(wantEnv, "\n") {
		t.Fatalf("Env = %q, want %q", session.Env, wantEnv)
	}
	for _, name := range []string{"bad\nname", strings.Repeat("x", 257)} {
		entry := validEntry()
		entry.groups["Desktop Entry"]["Name"] = name
		if _, ok := fromEntry(entry, "test.desktop"); ok {
			t.Errorf("invalid name %q was accepted", name)
		}
	}
	for _, names := range []string{"", "One;;Two", "Bad$Name"} {
		entry := validEntry()
		entry.groups["Desktop Entry"]["DesktopNames"] = names
		if _, ok := fromEntry(entry, "test.desktop"); ok {
			t.Errorf("DesktopNames %q was accepted", names)
		}
	}
}

func TestValidID(t *testing.T) {
	for _, id := range []string{"test.desktop", "a_b-c+d.desktop", ".desktop", strings.Repeat("a", 247) + ".desktop"} {
		if !validID(id) {
			t.Errorf("validID(%q) = false", id)
		}
	}
	for _, id := range []string{"", "test", "test.desktopx", "a/b.desktop", "a b.desktop", "é.desktop", strings.Repeat("a", 248) + ".desktop"} {
		if validID(id) {
			t.Errorf("validID(%q) = true", id)
		}
	}
}

func TestRejectsUserPaths(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "entry.desktop")
	contents := []byte("[Desktop Entry]\nType=Application\nName=Test\nExec=true\n")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	if Trusted(path) {
		t.Fatal("trusted a user-owned temporary path")
	}
	if _, ok := parse(path); ok {
		t.Fatal("parsed a user-owned temporary path")
	}
	link := filepath.Join(directory, "link")
	if err := os.Symlink("/usr/bin/true", link); err != nil {
		t.Fatal(err)
	}
	if Trusted(link) {
		t.Fatal("trusted a symlink below a user-owned temporary path")
	}
	if Trusted("relative/path") {
		t.Fatal("trusted a relative path")
	}
	if !Trusted("/usr/bin/true") {
		t.Fatal("rejected the root-owned system executable")
	}
}

func TestSymlinkWalkChecksIntermediateLinksAncestorsAndCycles(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{"safe", "writable"} {
		if err := os.Mkdir(root+"/"+directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(root+"/writable", 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/target", []byte("trusted target"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"safe/bridge":     "../target",
		"trusted-link":    "safe/bridge",
		"absolute-link":   root + "/trusted-link",
		"writable/bridge": "../target",
		"unsafe-link":     "writable/bridge",
		"unowned-link":    "target",
		"owner-bypass":    "unowned-link",
		"dotdot-bypass":   "writable/../target",
		"cycle-a":         "cycle-b",
		"cycle-b":         "cycle-a",
		"self-cycle":      "self-cycle",
	} {
		if err := os.Symlink(target, root+"/"+link); err != nil {
			t.Fatal(err)
		}
	}

	uid := uint32(os.Getuid())
	check := func(path string, info os.FileInfo) bool {
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return false
		}
		// Model root ownership inside the private fixture. Only real
		// ancestors bypass the production mode check; unowned-link models
		// a non-root-owned symlink, whose mode is irrelevant.
		ancestor := false
		if path != root {
			relative, err := filepath.Rel(path, root)
			ancestor = err == nil && relative != ".." && !strings.HasPrefix(relative, "../")
		}
		return ancestor || (stat.Uid == uid && path != root+"/unowned-link" &&
			(info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o022 == 0))
	}
	for _, path := range []string{"target", "trusted-link", "absolute-link", "safe/../target"} {
		if !trustedWith(root+"/"+path, check) {
			t.Errorf("trustedWith rejected %q", path)
		}
	}
	for _, path := range []string{
		"unsafe-link",
		"owner-bypass",
		"dotdot-bypass",
		"writable/../target",
		"cycle-a",
		"self-cycle",
	} {
		if trustedWith(root+"/"+path, check) {
			t.Errorf("trustedWith accepted %q", path)
		}
	}
	if !Trusted("/bin/true") {
		t.Fatal("rejected a trusted distribution symlink")
	}
}

func TestDiscoveryMasksInvalidLocalEntriesAndSorts(t *testing.T) {
	root := t.TempDir()
	local := root + "/local"
	system := root + "/system"
	for _, directory := range []string{local, system} {
		if err := os.Mkdir(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	executable := root + "/exec"
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(executable, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(directory, id, body string) {
		t.Helper()
		if err := os.WriteFile(directory+"/"+id, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	valid := func(name string) string {
		return fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nExec=%s\n", name, executable)
	}
	write(local, "b.desktop", valid("local-b"))
	write(local, "a.desktop", "[Desktop Entry]\nType=Link\nName=local-a\nExec="+executable+"\n")
	write(local, "hidden.desktop", "[Desktop Entry]\nType=Application\nHidden=true\nName=local-hidden\nExec="+executable+"\n")
	if err := os.Mkdir(local+"/directory.desktop", 0o755); err != nil {
		t.Fatal(err)
	}
	write(system, "0.desktop", valid("system-0"))
	write(system, "a.desktop", valid("system-a"))
	write(system, "b.desktop", valid("system-b"))
	write(system, "c.desktop", valid("system-c"))
	write(system, "hidden.desktop", valid("system-hidden"))
	write(system, "directory.desktop", valid("system-directory"))

	sessions := discoverWith([]string{local, system}, func(string) bool { return true })
	var ids []string
	for _, session := range sessions {
		ids = append(ids, session.ID)
	}
	want := []string{"b.desktop", "0.desktop", "c.desktop"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("discovered IDs = %v, want %v", ids, want)
	}
	if sessions[0].Name != "local-b" {
		t.Fatalf("local priority was not retained: %+v", sessions[0])
	}
}

func TestParseRejectsOversizedAndMalformedFiles(t *testing.T) {
	root := t.TempDir()
	trusted := func(string) bool { return true }
	path := root + "/large.desktop"
	contents := "[Desktop Entry]\nType=Application\nName=Large\nExec=/usr/bin/true\n#" + strings.Repeat("x", maxSessionFileSize)
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseWithTrust(path, trusted); ok {
		t.Fatal("accepted a file larger than 64 KiB")
	}
	invalidUTF8 := root + "/invalid.desktop"
	if err := os.WriteFile(invalidUTF8, []byte{'[', ']', '\n', 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseWithTrust(invalidUTF8, trusted); ok {
		t.Fatal("accepted invalid UTF-8")
	}
	for _, input := range []string{
		"[Desktop Entry]\nType=Application\nName=Bad\\q\nExec=/usr/bin/true\n",
		"[Desktop Entry]\nType=Application\nName=Bad\nnot an entry\nExec=/usr/bin/true\n",
		"[Desktop Entry]\nType=Application\nName[en]=Bad\\q\nName=Good\nExec=/usr/bin/true\n",
	} {
		if _, ok := parseDesktopEntry(input); ok {
			t.Errorf("accepted malformed desktop entry %q", input)
		}
	}
}

func TestInstalledSessionsAreSupported(t *testing.T) {
	sessions := Discover()
	for _, id := range []string{"hyprland.desktop", "hyprland-uwsm.desktop", "weston.desktop"} {
		if _, err := os.Stat("/usr/share/wayland-sessions/" + id); err == nil {
			found := false
			for _, session := range sessions {
				if session.ID == id {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("missing installed session %s", id)
			}
		}
	}
	for _, session := range sessions {
		for _, value := range session.Env {
			if !strings.HasPrefix(value, "XDG_SESSION_") && !strings.HasPrefix(value, "XDG_CURRENT_DESKTOP=") {
				t.Errorf("unexpected environment entry %q", value)
			}
		}
	}
}
