package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/metalgrid/waylight/internal/themes"
)

func TestThemeRoots(t *testing.T) {
	t.Setenv("HOME", "/home/demo")
	t.Setenv("XDG_CONFIG_HOME", "relative")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_DIRS", "/site:relative:/other")
	t.Setenv("XDG_DATA_DIRS", "/vendor")
	config, data := themes.Roots(false)
	if !slices.Equal(config, []string{"/home/demo/.config", "/site", "/other", "/etc"}) || !slices.Equal(data, []string{"/home/demo/.local/share", "/vendor"}) {
		t.Fatalf("preview roots: %v %v", config, data)
	}
	config, data = themes.Roots(true)
	if !slices.Equal(config, []string{"/etc"}) || !slices.Equal(data, []string{"/usr/local/share", "/usr/share"}) {
		t.Fatalf("real mode used environment paths: %v %v", config, data)
	}
}

func TestThemeSelection(t *testing.T) {
	home, site := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_CONFIG_DIRS", site)
	t.Setenv("XDG_DATA_HOME", home)
	t.Setenv("XDG_DATA_DIRS", site)
	for _, root := range []string{home, site} {
		if err := os.MkdirAll(filepath.Join(root, "waylight/themes/tide"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(root, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "waylight/weld.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(site, `{"theme":"tide","palette":"light"}`)
	want := filepath.Join(home, "waylight/themes/tide")
	if o := themeOptions(options{}); o.themeDir != want || !o.light {
		t.Fatalf("site config and user data: %+v", o)
	}
	write(home, `{"theme":"tide","palette":"dark"}`)
	if o := themeOptions(options{}); o.light || o.themeDir != want {
		t.Fatalf("user config: %+v", o)
	}
	if !themeOptions(options{light: true}).light || themeOptions(options{themeDir: site}).themeDir != site {
		t.Fatal("explicit flags must override config")
	}
	for _, bad := range []string{`{`, `null`, `{"theme":"../other"}`, `{"theme":"/tmp"}`, `{"theme":"tide","palette":"blue"}`, `{"theme":"tide","extra":1}`} {
		write(home, bad)
		if o := themeOptions(options{}); o.themeDir != "" || o.light {
			t.Fatalf("did not fall back for %s: %+v", bad, o)
		}
	}
	write(home, `{"theme":"missing","palette":"light"}`)
	if o := themeOptions(options{}); o.themeDir != "" || !o.light {
		t.Fatalf("missing theme: %+v", o)
	}
}

func TestShippedThemes(t *testing.T) {
	// Use the package's shared base and each pair of palette files.
	p, err := newGreeter(nil, nil, options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tide", "ember"} {
		dir := t.TempDir()
		for _, file := range []string{"theme/base.css", "palettes/" + name + "/dark.css", "palettes/" + name + "/light.css"} {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(file)), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		files, err := themeFiles(dir, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.compileTheme(files, false); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		dark := p.ink("panel")
		p.switchTheme()
		if dark == p.ink("panel") {
			t.Fatalf("%s did not switch palettes", name)
		}
	}
}
