package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing/fstest"

	"github.com/metalgrid/waylight/internal/sessions"
	"github.com/metalgrid/waylight/internal/themes"
	"golang.org/x/sys/unix"
)

const maxThemeFileSize = themes.MaxCSS

// themeFiles snapshots CSS and optional artwork before the compiler reads them.
func themeFiles(dir string, real bool) (fs.FS, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, fmt.Errorf("theme: directory must be an absolute, clean path")
	}
	files := make(fstest.MapFS, 3)
	for _, name := range []string{"base.css", "light.css", "dark.css"} {
		path := filepath.Join(dir, name)
		data, err := readThemeFile(path, real, maxThemeFileSize)
		if err != nil {
			return nil, err
		}
		files[name] = &fstest.MapFile{Data: data, Mode: 0o444}
	}
	for _, name := range []string{"wallpaper.png", "wallpaper.jpg"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		data, err := readThemeFile(path, real, themes.MaxWallpaper)
		if err != nil {
			return nil, err
		}
		files[name] = &fstest.MapFile{Data: data, Mode: 0o444}
	}
	return files, nil
}

func readThemeFile(path string, real bool, limit int) ([]byte, error) {
	if real && !sessions.Trusted(path) {
		return nil, fmt.Errorf("theme: untrusted path %s", path)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("theme: open %s: %w", path, err)
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("theme: stat %s: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		file.Close()
		return nil, fmt.Errorf("theme: %s must be a regular file no larger than %d bytes", path, limit)
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	closeErr := file.Close()
	if err != nil {
		return nil, fmt.Errorf("theme: read %s: %w", path, err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("theme: close %s: %w", path, closeErr)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("theme: %s exceeds %d bytes", path, limit)
	}
	return data, nil
}
