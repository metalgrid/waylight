//go:build linux

// Package state stores the preferred session and username for a later handoff.
// It validates session IDs itself and does not depend on the sessions package.
package state

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// errDenied is returned whenever a state path, directory, or file fails the
// private-state policy. Load deliberately maps every such failure to empty values.
var errDenied = errors.New("state: unsafe state path or file")

// Load returns the remembered session ID and username. Each preference fails
// soft independently, matching the Rust greeter's optional startup state.
func Load(dir string) (sessionID, username string) {
	sessionID, _ = loadValue(dir, "session", validSessionID)
	username, _ = loadValue(dir, "username", validUsername)
	return sessionID, username
}

// Save atomically replaces each preference after a successful handoff. Both
// writes are attempted so one unavailable preference does not suppress the other.
func Save(dir, sessionID, username string) error {
	if !validSessionID(sessionID) {
		return fmt.Errorf("%w: invalid session ID", errDenied)
	}
	if !validUsername(username) {
		return fmt.Errorf("%w: invalid username", errDenied)
	}

	var errs []error
	if err := saveValue(dir, "session", sessionID, validSessionID); err != nil {
		errs = append(errs, err)
	}
	if err := saveValue(dir, "username", username, validUsername); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func validSessionID(id string) bool {
	if len(id) > 255 || !strings.HasSuffix(id, ".desktop") {
		return false
	}
	for index := 0; index < len(id); index++ {
		char := id[index]
		if !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') &&
			!(char >= '0' && char <= '9') && !strings.ContainsRune("_-+.", rune(char)) {
			return false
		}
	}
	return true
}

func validUsername(username string) bool {
	return username != "" && len(username) <= 256 && utf8.ValidString(username) &&
		!strings.ContainsFunc(username, unicode.IsControl)
}

// openDirectory walks from the root without following links. Ancestors may be
// root-owned, with a sticky root-owned directory such as /tmp exempt from the
// writable-mode check. The final directory must be owned by the caller and 0700.
func openDirectory(path string) (result int, err error) {
	if !filepath.IsAbs(path) {
		return -1, errDenied
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("state: open state root: %w", err)
	}
	defer func() {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
	}()

	uid := uint32(os.Geteuid())
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return -1, errDenied
		}
		next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if openErr != nil {
			return -1, fmt.Errorf("state: open state directory: %w", openErr)
		}
		var stat unix.Stat_t
		if err := unix.Fstat(next, &stat); err != nil {
			_ = unix.Close(next)
			return -1, fmt.Errorf("state: stat state directory: %w", err)
		}
		rootSticky := stat.Uid == 0 && stat.Mode&0o1000 != 0
		if (stat.Uid != 0 && stat.Uid != uid) || (stat.Mode&0o022 != 0 && !rootSticky) {
			_ = unix.Close(next)
			return -1, errDenied
		}
		_ = unix.Close(fd)
		fd = next
	}

	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return -1, fmt.Errorf("state: stat private directory: %w", err)
	}
	if stat.Uid != uid || stat.Mode&0o777 != 0o700 {
		return -1, errDenied
	}
	result = fd
	fd = -1
	return result, nil
}

func safeFile(stat *unix.Stat_t) bool {
	return stat.Uid == uint32(os.Geteuid()) && stat.Mode&0o170777 == 0o100600 && stat.Nlink == 1
}

func checkFile(dirFD int, name string) error {
	var stat unix.Stat_t
	err := unix.Fstatat(dirFD, name, &stat, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("state: inspect %s: %w", name, err)
	}
	if !safeFile(&stat) {
		return errDenied
	}
	return nil
}

func loadValue(path, name string, valid func(string) bool) (string, error) {
	dirFD, err := openDirectory(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = unix.Close(dirFD) }()
	if err := checkFile(dirFD, name); err != nil {
		return "", err
	}

	fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("state: open %s: %w", name, err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || !safeFile(&stat) {
		_ = unix.Close(fd)
		if err != nil {
			return "", fmt.Errorf("state: stat %s: %w", name, err)
		}
		return "", errDenied
	}
	file := os.NewFile(uintptr(fd), name)
	if file == nil {
		_ = unix.Close(fd)
		return "", errDenied
	}
	defer func() { _ = file.Close() }()

	// One byte beyond the largest valid value prevents accepting a valid prefix
	// of a truncated read. Limited reading also bounds malformed large files.
	data, err := io.ReadAll(io.LimitReader(file, 257))
	if err != nil {
		return "", fmt.Errorf("state: read %s: %w", name, err)
	}
	value := string(data)
	if !utf8.ValidString(value) || !valid(value) {
		return "", errDenied
	}
	return value, nil
}

func saveValue(path, target, value string, valid func(string) bool) (err error) {
	if !valid(value) {
		return errDenied
	}
	dirFD, err := openDirectory(path)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(dirFD) }()
	if err := checkFile(dirFD, target); err != nil {
		return err
	}

	temporary := fmt.Sprintf(".%s-%d", target, os.Getpid())
	fd, err := unix.Openat(
		dirFD,
		temporary,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC,
		0o600,
	)
	if err != nil {
		return fmt.Errorf("state: create temporary %s: %w", target, err)
	}
	file := os.NewFile(uintptr(fd), temporary)
	if file == nil {
		_ = unix.Close(fd)
		_ = unix.Unlinkat(dirFD, temporary, 0)
		return errDenied
	}
	defer func() { _ = file.Close() }()
	defer func() {
		if err != nil {
			_ = unix.Unlinkat(dirFD, temporary, 0)
		}
	}()

	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil {
		return fmt.Errorf("state: stat temporary %s: %w", target, err)
	}
	if !safeFile(&stat) {
		return errDenied
	}
	written, err := io.WriteString(file, value)
	if err != nil {
		return fmt.Errorf("state: write %s: %w", target, err)
	}
	if written != len(value) {
		return fmt.Errorf("state: write %s: %w", target, io.ErrShortWrite)
	}
	// Atomic replacement is advisory preference storage, not crash-durable data;
	// delaying a scheduled handoff for a disk flush is intentionally avoided.
	if err = unix.Renameat(dirFD, temporary, dirFD, target); err != nil {
		return fmt.Errorf("state: replace %s: %w", target, err)
	}
	return nil
}
