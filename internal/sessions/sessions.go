// Package sessions discovers trusted Wayland desktop entries and builds the
// command and environment passed to greetd. It does not use the user's PATH or
// copy the greeter's environment into a session.
package sessions

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const maxSessionFileSize = 64 * 1024

// Session is one validated Wayland session.
type Session struct {
	ID, Name, Command string
	Env               []string
}

type trustFunc func(string) bool

type desktopEntry struct {
	groups map[string]map[string]string
}

type pendingKey struct {
	name  string
	value string
}

// Trusted reports whether path is absolute and every traversed component is
// root-owned and not group/world-writable. Symlinks must be root-owned, but
// their mode bits are irrelevant. Every link target and ancestor is checked
// before a following .. component is applied.
func Trusted(path string) bool {
	return trustedWith(path, func(_ string, info os.FileInfo) bool {
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 {
			return false
		}
		return info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o022 == 0
	})
}

// trustedWith keeps the ownership policy injectable for private fixtures that
// cannot chown files to root without changing the host.
func trustedWith(path string, check func(string, os.FileInfo) bool) bool {
	if !filepath.IsAbs(path) {
		return false
	}

	pending := pathComponents(path)
	resolved := ""
	links := 0
	for len(pending) != 0 {
		part := pending[0]
		pending = pending[1:]
		if part == ".." {
			resolved = popPathComponent(resolved)
		} else {
			resolved = pushPathComponent(resolved, part)
		}

		info, err := os.Lstat(resolved)
		if err != nil || !check(resolved, info) {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			if links > 40 {
				return false
			}
			target, err := os.Readlink(resolved)
			if err != nil {
				return false
			}
			resolved = popPathComponent(resolved)
			targetParts := pathComponents(target)
			pending = append(targetParts, pending...)
		} else if len(pending) != 0 && !info.IsDir() {
			return false
		}
	}
	return true
}

// pathComponents follows Rust's Unix Path::components normalization: repeated
// separators and interior . components disappear, while .. is retained. A
// leading . in a relative symlink target remains a traversed component.
func pathComponents(path string) []string {
	if path == "" {
		return nil
	}
	absolute := strings.HasPrefix(path, "/")
	parts := make([]string, 0, strings.Count(path, "/")+1)
	if absolute {
		parts = append(parts, "/")
	}
	first := true
	for part := range strings.SplitSeq(path, "/") {
		if part == "" {
			continue
		}
		if part == "." {
			if !absolute && first {
				parts = append(parts, part)
			}
			first = false
			continue
		}
		parts = append(parts, part)
		first = false
	}
	return parts
}

func pushPathComponent(resolved, part string) string {
	if strings.HasPrefix(part, "/") {
		return part
	}
	if resolved == "" {
		return part
	}
	if strings.HasSuffix(resolved, "/") {
		return resolved + part
	}
	return resolved + "/" + part
}

func popPathComponent(resolved string) string {
	if resolved == "" || resolved == "/" {
		return resolved
	}
	before, _, ok := strings.CutLast(resolved, "/")
	if !ok {
		return ""
	}
	if before == "" {
		return "/"
	}
	return before
}

func fileName(path string) (string, bool) {
	parts := pathComponents(path)
	if len(parts) == 0 {
		return "", false
	}
	name := parts[len(parts)-1]
	if name == "/" || name == "." || name == ".." {
		return "", false
	}
	return name, true
}

func resolveWith(executable string, trusted trustFunc) (string, bool) {
	var paths []string
	switch {
	case strings.HasPrefix(executable, "/"):
		paths = []string{executable}
	case strings.Contains(executable, "/"):
		return "", false
	default:
		// Concatenation deliberately preserves . and .. for the trust walker;
		// filepath.Join would clean them before their ancestors were checked.
		paths = []string{
			"/usr/local/bin/" + executable,
			"/usr/bin/" + executable,
			"/bin/" + executable,
		}
	}
	for _, path := range paths {
		if !trusted(path) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		if !utf8.ValidString(path) {
			return "", false
		}
		return path, true
	}
	return "", false
}

func quote(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
}

func safeWord(word string) bool {
	if word == "" {
		return false
	}
	for index := range len(word) {
		c := word[index]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("/_-.+:=@,", rune(c)) {
			continue
		}
		return false
	}
	return true
}

func command(exec string) (string, bool) {
	return commandWith(exec, Trusted)
}

func commandWith(exec string, trusted trustFunc) (string, bool) {
	// This is intentionally not a desktop-entry shell parser. Only the small
	// ASCII word subset accepted by the Rust greeter is supported.
	for index := range len(exec) {
		c := exec[index]
		if c != ' ' && c != '\t' && (c < 0x21 || c > 0x7e) {
			return "", false
		}
	}
	words := slices.Collect(strings.FieldsFuncSeq(exec, func(r rune) bool {
		return r == ' ' || r == '\t'
	}))
	if len(words) == 0 {
		return "", false
	}
	for _, word := range words {
		if !safeWord(word) {
			return "", false
		}
	}
	resolved, ok := resolveWith(words[0], trusted)
	if !ok {
		return "", false
	}
	words[0] = resolved
	quoted := make([]string, len(words))
	for index, word := range words {
		quoted[index] = quote(word)
	}
	return strings.Join(quoted, " "), true
}

func validID(id string) bool {
	if len(id) > 255 || !strings.HasSuffix(id, ".desktop") {
		return false
	}
	for index := range len(id) {
		c := id[index]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("_-+.", rune(c)) {
			continue
		}
		return false
	}
	return true
}

func parse(path string) (Session, bool) {
	return parseWithTrust(path, Trusted)
}

func parseWithTrust(path string, trusted trustFunc) (Session, bool) {
	id, ok := fileName(path)
	if !ok || !utf8.ValidString(id) || !validID(id) {
		return Session{}, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSessionFileSize || !trusted(path) {
		return Session{}, false
	}
	entry, ok := readDesktopEntry(path)
	if !ok {
		return Session{}, false
	}
	return fromEntryWithTrust(entry, id, trusted)
}

func readDesktopEntry(path string) (desktopEntry, bool) {
	contents, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(contents) {
		return desktopEntry{}, false
	}
	return parseDesktopEntry(string(contents))
}

type lineKind uint8

const (
	lineComment lineKind = iota
	lineGroup
	lineEntry
)

func parseLine(line string) (lineKind, string, string, bool) {
	if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
		return lineComment, "", "", true
	}
	if line[0] == '[' {
		group, _, ok := strings.CutLast(line[1:], "]")
		if !ok {
			return lineComment, "", "", false
		}
		return lineGroup, group, "", true
	}
	key, value, ok := strings.Cut(line, "=")
	if !ok || key == "" {
		return lineComment, "", "", false
	}
	return lineEntry, key, value, true
}

// formatValue implements the desktop-entry string escapes used by the Rust
// crate. Exec and TryExec bypass it, as they do in that crate.
func formatValue(input string) (string, bool) {
	input = strings.TrimPrefix(input, " ")
	var result strings.Builder
	result.Grow(len(input))
	for index := 0; index < len(input); {
		if input[index] != '\\' {
			result.WriteByte(input[index])
			index++
			continue
		}
		if index+1 >= len(input) {
			return "", false
		}
		switch input[index+1] {
		case 's':
			result.WriteByte(' ')
		case 'n':
			result.WriteByte('\n')
		case 't':
			result.WriteByte('\t')
		case 'r':
			result.WriteByte('\r')
		case '\\':
			result.WriteByte('\\')
		default:
			return "", false
		}
		index += 2
	}
	return result.String(), true
}

func parseDesktopEntry(input string) (desktopEntry, bool) {
	entry := desktopEntry{groups: make(map[string]map[string]string)}
	if input == "" {
		return entry, true
	}
	lines := slices.Collect(strings.SplitSeq(input, "\n"))
	terminated := strings.HasSuffix(input, "\n")
	if terminated {
		lines = lines[:len(lines)-1]
	}

	activeGroup := ""
	haveGroup := false
	var pending *pendingKey
	ensureGroup := func(name string) {
		if entry.groups[name] == nil {
			entry.groups[name] = make(map[string]string)
		}
	}
	flushPending := func() bool {
		if pending == nil {
			return true
		}
		if !haveGroup {
			return false
		}
		ensureGroup(activeGroup)
		entry.groups[activeGroup][pending.name] = pending.value
		pending = nil
		return true
	}

	for index, line := range lines {
		// Rust str::lines removes the CR in CRLF, but not a lone final CR.
		if index < len(lines)-1 || terminated {
			line = strings.TrimSuffix(line, "\r")
		}
		kind, first, second, ok := parseLine(line)
		if !ok {
			return desktopEntry{}, false
		}
		switch kind {
		case lineComment:
			continue
		case lineGroup:
			if !flushPending() {
				return desktopEntry{}, false
			}
			if haveGroup {
				ensureGroup(activeGroup)
			}
			activeGroup = first
			haveGroup = true
		case lineEntry:
			value := second
			if first != "Exec" && first != "TryExec" {
				value, ok = formatValue(second)
				if !ok {
					return desktopEntry{}, false
				}
			}
			// The Rust caller supplies an empty locale filter, so localized
			// values are ignored after their syntax and escapes are validated.
			if strings.HasSuffix(first, "]") && strings.Contains(first, "[") {
				continue
			}
			if first == "X-Ubuntu-Gettext-Domain" {
				continue
			}
			if !flushPending() {
				return desktopEntry{}, false
			}
			pending = &pendingKey{name: strings.TrimSpace(first), value: value}
		}
	}
	if !flushPending() {
		return desktopEntry{}, false
	}
	if haveGroup {
		ensureGroup(activeGroup)
	}
	return entry, true
}

func fromEntry(entry desktopEntry, id string) (Session, bool) {
	return fromEntryWithTrust(entry, id, Trusted)
}

func fromEntryWithTrust(entry desktopEntry, id string, trusted trustFunc) (Session, bool) {
	values := entry.groups["Desktop Entry"]
	if values["Type"] != "Application" {
		return Session{}, false
	}
	for _, flag := range []string{"Hidden", "NoDisplay", "Terminal"} {
		if value, ok := values[flag]; ok && value != "false" {
			return Session{}, false
		}
	}
	if executable, ok := values["TryExec"]; ok {
		if !safeWord(executable) {
			return Session{}, false
		}
		if _, ok := resolveWith(executable, trusted); !ok {
			return Session{}, false
		}
	}
	name, ok := values["Name"]
	if !ok || name == "" || len(name) > 256 || !utf8.ValidString(name) {
		return Session{}, false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return Session{}, false
		}
	}
	exec, ok := values["Exec"]
	if !ok {
		return Session{}, false
	}
	cmd, ok := commandWith(exec, trusted)
	if !ok {
		return Session{}, false
	}

	desktopID := id
	for strings.HasSuffix(desktopID, ".desktop") {
		desktopID = strings.TrimSuffix(desktopID, ".desktop")
	}
	env := []string{
		"XDG_SESSION_TYPE=wayland",
		"XDG_SESSION_DESKTOP=" + desktopID,
	}
	if desktops, ok := values["DesktopNames"]; ok {
		names := slices.Collect(strings.SplitSeq(strings.TrimRight(desktops, ";"), ";"))
		for _, name := range names {
			if !safeWord(name) {
				return Session{}, false
			}
		}
		env = append(env, "XDG_CURRENT_DESKTOP="+strings.Join(names, ":"))
	}
	return Session{ID: id, Name: name, Command: cmd, Env: env}, true
}

// Discover returns trusted sessions from the two fixed system directories.
// Local entries have priority, and even an invalid or hidden local entry masks
// the same ID in the lower-priority directory.
func Discover() []Session {
	return discoverWith([]string{
		"/usr/local/share/wayland-sessions",
		"/usr/share/wayland-sessions",
	}, Trusted)
}

func discoverWith(directories []string, trusted trustFunc) []Session {
	seen := make(map[string]struct{})
	sessions := make([]Session, 0)
	for _, directory := range directories {
		if !trusted(directory) {
			continue
		}
		entries, err := os.ReadDir(directory)
		if err != nil {
			continue
		}
		paths := make([]string, 0, len(entries))
		for _, entry := range entries {
			paths = append(paths, filepath.Join(directory, entry.Name()))
		}
		slices.Sort(paths)
		for _, path := range paths {
			id, ok := fileName(path)
			if !ok || !utf8.ValidString(id) {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			// Mark the ID before parsing so every local entry masks lower
			// priority entries, including malformed and hidden ones.
			seen[id] = struct{}{}
			if session, ok := parseWithTrust(path, trusted); ok {
				sessions = append(sessions, session)
			}
		}
	}
	return sessions
}
