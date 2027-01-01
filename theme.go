package main

import (
	"embed"
	"errors"
	"image"
	"image/draw"
	"io/fs"
	"log"

	"github.com/metalgrid/waylight/internal/themes"
	"github.com/metalgrid/weld/ui"
	"github.com/metalgrid/weld/ui/widget"
)

//go:embed theme/*.css
var prism embed.FS

func (p *greeter) loadTheme(o options) error {
	if o.themeDir != "" {
		files, err := themeFiles(o.themeDir, o.real)
		if err == nil {
			err = p.compileTheme(files, o.light)
		}
		if err == nil {
			return nil
		}
		log.Printf("Cannot load external theme. Using Prism: %v", err)
	}
	files, err := fs.Sub(prism, "theme")
	if err != nil {
		return err
	}
	return p.compileTheme(files, o.light)
}

func (p *greeter) compileTheme(files fs.FS, light bool) error {
	images := make(map[string][]byte)
	for _, name := range []string{"wallpaper.png", "wallpaper.jpg"} {
		data, err := fs.ReadFile(files, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		images[name] = data
	}
	img, err := themes.Wallpaper(images)
	if err != nil {
		return err
	}
	sky := p.images["sky"]
	if img != nil {
		rgba, ok := img.(*image.RGBA)
		if !ok {
			rgba = image.NewRGBA(img.Bounds())
			draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
		}
		sky, err = ui.NewImage(rgba)
		if err != nil {
			return err
		}
	}
	var fields []ui.Element
	for _, child := range p.controls {
		if _, button := child.(*widget.Button); !button {
			fields = append(fields, child)
		}
	}
	fields = append(fields, p.notice)
	theme, err := themes.Compile(files, light, fields...)
	if err != nil {
		return err
	}
	p.theme, p.light, p.wallpaper = theme, light, sky
	return nil
}

func (p *greeter) switchTheme() {
	if err := p.theme.SetDark(p.light); err != nil {
		log.Print(err)
		return
	}
	p.light = !p.light
}

func (p *greeter) ink(key string) ui.Color {
	style, _ := p.theme.Styles().Lookup(key, 0)
	color, _ := style.Foreground()
	return color
}
