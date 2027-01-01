package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThemeFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"base.css", "light.css", "dark.css", "extra.css"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := themeFiles(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(files, ".")
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries: %v, %v", entries, err)
	}
	for _, name := range []string{"base.css", "light.css", "dark.css"} {
		data, err := fs.ReadFile(files, name)
		if err != nil || string(data) != name {
			t.Fatalf("%s: %q, %v", name, data, err)
		}
	}
	if _, err := fs.ReadFile(files, "extra.css"); err == nil {
		t.Fatal("exposed extra file")
	}
	if _, err := themeFiles(dir, true); err == nil {
		t.Fatal("accepted untrusted temporary path in real mode")
	}
}

func TestThemeFilesRejectInvalid(t *testing.T) {
	for _, kind := range []string{"missing", "symlink", "directory", "large"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"base.css", "light.css", "dark.css"} {
				if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(dir, "base.css")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "symlink":
				if err := os.Symlink("light.css", path); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			case "large":
				if err := os.WriteFile(path, []byte(strings.Repeat("x", maxThemeFileSize+1)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := themeFiles(dir, false); err == nil {
				t.Fatalf("accepted %s", kind)
			}
		})
	}
	for _, dir := range []string{"", "relative", "/tmp/../tmp"} {
		if _, err := themeFiles(dir, false); err == nil {
			t.Fatalf("accepted %q", dir)
		}
	}
}
