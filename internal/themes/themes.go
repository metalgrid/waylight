// Package themes discovers and validates greeter themes.
package themes

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing/fstest"

	"github.com/metalgrid/waylight/internal/sessions"
	"github.com/metalgrid/weld/ui"
	"github.com/metalgrid/weld/ui/widget"
)

const systemData = "/usr/local/share:/usr/share"
const Store = "/var/lib/waylight-themes"
const MaxCSS = 1024 * 1024
const MaxWallpaper = 16 * 1024 * 1024

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Theme identifies a complete installed theme, or embedded Prism when Dir is empty.
type Theme struct{ Name, Dir string }

func ValidName(name string) bool { return namePattern.MatchString(name) }

// Resolve applies the same precedence to discovery and configured theme names.
func Resolve(name string, dataRoots []string, real bool) string {
	if !ValidName(name) {
		return ""
	}
	for _, root := range dataRoots {
		dir := filepath.Join(root, "waylight", "themes", name)
		if info, err := os.Stat(dir); err == nil && info.IsDir() && (!real || sessions.Trusted(dir)) {
			return dir
		}
	}
	dir := filepath.Join(Store, name)
	if info, err := os.Stat(dir); err == nil && info.IsDir() && (!real || sessions.Trusted(dir)) {
		return dir
	}
	return ""
}

// Roots returns the configuration and data roots in lookup order.
func Roots(real bool) (config, data []string) {
	if real {
		return []string{"/etc"}, filepath.SplitList(systemData)
	}
	home := os.Getenv("HOME")
	roots := func(kind, fallback, defaults string) []string {
		var dirs []string
		if dir := os.Getenv("XDG_" + kind + "_HOME"); filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		} else if filepath.IsAbs(home) {
			dirs = append(dirs, filepath.Join(home, fallback))
		}
		paths := os.Getenv("XDG_" + kind + "_DIRS")
		if paths == "" {
			paths = defaults
		}
		for _, dir := range filepath.SplitList(paths) {
			if filepath.IsAbs(dir) {
				dirs = append(dirs, dir)
			}
		}
		return dirs
	}
	return append(roots("CONFIG", ".config", "/etc/xdg"), "/etc"), roots("DATA", ".local/share", systemData)
}

// Installed returns each name once, with the same precedence as Resolve.
func Installed(real bool) []Theme {
	_, roots := Roots(real)
	dirs := make([]string, 0, len(roots)+1)
	for _, root := range roots {
		dirs = append(dirs, filepath.Join(root, "waylight", "themes"))
	}
	dirs = append(dirs, Store)
	names := map[string]bool{"prism": true}
	for _, dir := range dirs {
		if real && !sessions.Trusted(dir) {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !ValidName(e.Name()) {
				continue
			}
			info, err := os.Stat(filepath.Join(dir, e.Name()))
			if err == nil && info.IsDir() {
				names[e.Name()] = true
			}
		}
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	slices.Sort(sorted)
	result := make([]Theme, 0, len(sorted))
	for _, name := range sorted {
		dir := Resolve(name, roots, real)
		if dir != "" || name == "prism" {
			result = append(result, Theme{Name: name, Dir: dir})
		}
	}
	return result
}

// Wallpaper validates the optional image and returns the decoded pixels.
func Wallpaper(files map[string][]byte) (image.Image, error) {
	png, p := files["wallpaper.png"]
	jpg, j := files["wallpaper.jpg"]
	if p && j {
		return nil, fmt.Errorf("themes: only one wallpaper is allowed")
	}
	if !p && !j {
		return nil, nil
	}
	data, format := png, "png"
	if j {
		data, format = jpg, "jpeg"
	}
	if len(data) == 0 || len(data) > MaxWallpaper {
		return nil, fmt.Errorf("themes: wallpaper exceeds size limit or is empty")
	}
	if (p && !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))) || (j && !bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff})) {
		return nil, fmt.Errorf("themes: invalid wallpaper signature")
	}
	cfg, got, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || got != format {
		return nil, fmt.Errorf("themes: invalid wallpaper header")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 16*1024*1024 {
		return nil, fmt.Errorf("themes: wallpaper dimensions exceed limits")
	}
	img, got, err := image.Decode(bytes.NewReader(data))
	if err != nil || got != format {
		return nil, fmt.Errorf("themes: invalid wallpaper image")
	}
	return img, nil
}

// Compile uses the same style subjects and visibility requirements as the greeter.
func Compile(files fs.FS, light bool, elements ...ui.Element) (*widget.FileTheme, error) {
	const interactive = widget.StyleHover | widget.StyleFocus | widget.StyleActive
	var opts widget.ThemeOptions
	for _, key := range []string{"wallpaper", "veil", "panel", "divider", "message", "success", "failure", "control", "primary", "focus-ring", "tile", "avatar", "field-edge", "field-halo"} {
		s := widget.StyleSubject{Key: key, Type: key}
		switch key {
		case "panel":
			s.Parts = []string{"body"}
		case "avatar":
			s.Parts = []string{"face"}
		case "control", "primary", "field-edge":
			s.States = interactive
		case "tile":
			s.States = interactive | widget.StyleSelected
		}
		opts.Subjects = append(opts.Subjects, s)
	}
	theme, err := opts.LoadThemeFS(files, "base.css", "light.css", "dark.css", elements...)
	if err != nil {
		return nil, err
	}
	for _, dark := range []bool{light, !light} {
		if err := theme.SetDark(dark); err != nil {
			return nil, err
		}
		for _, key := range []string{"panel", "wallpaper", "message", "success", "failure", "primary"} {
			style, _ := theme.Styles().Lookup(key, 0)
			if c, ok := style.Foreground(); !ok || c.A == 0 {
				return nil, fmt.Errorf("%s needs a visible text color", key)
			}
		}
	}
	return theme, nil
}

// Validate checks the complete allowed file set and compiles both palettes.
func Validate(files map[string][]byte) error {
	fsys := fstest.MapFS{}
	for name, data := range files {
		switch name {
		case "base.css", "dark.css", "light.css":
			if len(data) > MaxCSS {
				return fmt.Errorf("themes: %s exceeds size limit", name)
			}
			fsys[name] = &fstest.MapFile{Data: data}
		case "wallpaper.png", "wallpaper.jpg":
		default:
			return fmt.Errorf("themes: unexpected file %q", name)
		}
	}
	for _, name := range []string{"base.css", "dark.css", "light.css"} {
		if _, ok := files[name]; !ok {
			return fmt.Errorf("themes: missing %s", name)
		}
	}
	if _, err := Wallpaper(files); err != nil {
		return err
	}
	style := widget.DefaultStyle()
	notice := widget.NewParagraph("notice-text", "", style)
	elements := []ui.Element{widget.NewDropdown("session", nil, widget.NewDropdownState(), style, nil), widget.NewScrollView("notice", notice, style), notice, widget.NewInputBox("username", widget.NewTextState(), style, nil), widget.NewPasswordBox("password", widget.NewTextState(), style, nil), widget.NewInputBox("answer", widget.NewTextState(), style, nil)}
	_, err := Compile(fsys, false, elements...)
	return err
}
