package themes

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, name := range []string{"base.css", "dark.css", "light.css"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "theme", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = b
	}
	return files
}

func TestValidate(t *testing.T) {
	files := fixture(t)
	if err := Validate(files); err != nil {
		t.Fatal(err)
	}
	files["light.css"] = []byte("panel {")
	if err := Validate(files); err == nil {
		t.Fatal("accepted broken inactive palette")
	}
	files = fixture(t)
	files["extra.css"] = []byte("x")
	if err := Validate(files); err == nil {
		t.Fatal("accepted unknown file")
	}
	files = fixture(t)
	delete(files, "base.css")
	if err := Validate(files); err == nil {
		t.Fatal("accepted missing base")
	}
	files = fixture(t)
	files["base.css"] = make([]byte, MaxCSS+1)
	if err := Validate(files); err == nil {
		t.Fatal("accepted oversized css")
	}
}

func TestWallpaper(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"wallpaper.png": b.Bytes()}
	got, err := Wallpaper(files)
	if err != nil || got == nil || got.Bounds() != img.Bounds() {
		t.Fatalf("valid image: %v", err)
	}
	files["wallpaper.jpg"] = b.Bytes()
	if _, err := Wallpaper(files); err == nil {
		t.Fatal("accepted two wallpapers")
	}
	delete(files, "wallpaper.png")
	if _, err := Wallpaper(files); err == nil {
		t.Fatal("accepted mismatched signature")
	}
	files = map[string][]byte{"wallpaper.png": b.Bytes()[:20]}
	if _, err := Wallpaper(files); err == nil {
		t.Fatal("accepted truncated image")
	}
	var wide bytes.Buffer
	if err := png.Encode(&wide, image.NewRGBA(image.Rect(0, 0, 8193, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := Wallpaper(map[string][]byte{"wallpaper.png": wide.Bytes()}); err == nil {
		t.Fatal("accepted oversized dimensions")
	}
}

func TestDiscoveryAndNames(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_DATA_DIRS", root)
	dir := filepath.Join(root, "waylight", "themes", "aurora")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if !ValidName("aurora-1") || ValidName("../bad") || ValidName("A") {
		t.Fatal("name validation")
	}
	if got := Resolve("aurora", []string{root}, false); got != dir {
		t.Fatalf("resolved %q", got)
	}
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "waylight", "themes", "aurora"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_DIRS", other)
	found := false
	for _, entry := range Installed(false) {
		if entry.Name == "aurora" {
			if found || entry.Dir != dir {
				t.Fatal("duplicate or lower-priority theme")
			}
			found = true
		}
	}
	if !found {
		t.Fatal("theme not discovered")
	}
	if Resolve("aurora", []string{root}, true) != "" {
		t.Fatal("real mode trusted user path")
	}
}
