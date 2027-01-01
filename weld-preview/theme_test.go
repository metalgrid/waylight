package main

import (
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/metalgrid/weld/ui"
	"github.com/metalgrid/weld/ui/widget"
)

func TestThemeWallpaper(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"base.css", "light.css", "dark.css"} {
		data, err := prism.ReadFile("theme/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := setup(t).greeter
	img := image.NewRGBA(image.Rect(0, 0, 96, 60))
	for _, name := range []string{"wallpaper.png", "wallpaper.jpg"} {
		path := filepath.Join(dir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if name == "wallpaper.png" {
			err = png.Encode(f, img)
		} else {
			err = jpeg.Encode(f, img, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if err = p.loadTheme(options{themeDir: dir}); err != nil || p.wallpaper.Size() != img.Bounds().Size() {
			t.Fatalf("%s: %v, %v", name, p.wallpaper.Size(), err)
		}
		if err = os.WriteFile(path, []byte("not an image"), 0600); err != nil {
			t.Fatal(err)
		}
		if err = p.loadTheme(options{themeDir: dir}); err != nil || p.wallpaper != p.images["sky"] {
			t.Fatalf("expected mountain fallback for %s: %v", name, err)
		}
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExternalTheme(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"base.css", "light.css", "dark.css"} {
		data, err := prism.ReadFile("theme/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "dark.css" {
			data = append(data, `
primary { gradient: none; background-color: #cf3020; }
tile:selected { border-color: #cf3020; }
password { background-color: #cf3020; }`...)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := newGreeter(nil, nil, options{themeDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	red := ui.Color{R: 207, G: 48, B: 32, A: 255}
	tile, _ := p.theme.Styles().Lookup("tile", widget.StyleSelected)
	if edge, ok := tile.BorderColor(); !ok || edge != red {
		t.Fatal("external selected tile style missing")
	}
	for _, child := range p.controls {
		if child.ID() == "password" {
			style, err := p.theme.HostStyle(child)
			if err != nil || style.BackgroundColor != red {
				t.Fatalf("external password style missing: %v", err)
			}
		}
	}
	s := screen{greeter: p, t: t}
	s.layout()
	ctx := ui.NewPaintContext(ui.Point{})
	p.Paint(ctx)
	found := false
	for _, cmd := range ctx.Commands() {
		if cmd.Type == ui.PaintRoundedRect && cmd.Color == red && cmd.Rect == expand(p.boxes["submit"], -1) {
			found = true
		}
	}
	if !found {
		t.Fatal("custom sign-in fill missing from paint commands")
	}
	p.switchTheme()
	primary, _ := p.theme.Styles().Lookup("primary", 0)
	if gradient, _ := primary.Gradient(); gradient == nil {
		t.Fatal("light palette lost its gradient")
	}

	// A broken inactive palette must reject the entire external theme.
	if err := os.WriteFile(filepath.Join(dir, "light.css"), []byte("panel {"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.loadTheme(options{themeDir: dir}); err != nil {
		t.Fatal(err)
	}
	primary, _ = p.theme.Styles().Lookup("primary", 0)
	if gradient, _ := primary.Gradient(); gradient == nil || p.light {
		t.Fatal("expected the embedded dark theme")
	}
}
