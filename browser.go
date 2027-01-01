package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"slices"
	"testing/fstest"
	"time"

	"github.com/metalgrid/waylight/internal/catalog"
	"github.com/metalgrid/waylight/internal/themeclient"
	"github.com/metalgrid/waylight/internal/themes"
	"github.com/metalgrid/weld"
	"github.com/metalgrid/weld/ui"
	"github.com/metalgrid/weld/ui/widget"
)

// browser keeps all presentation state on the Weld thread. Workers only return
// immutable results through Window.Post.
type browser struct {
	window        *weld.Window
	ctx           context.Context
	base          *greeter
	tab           int
	page          int
	selected      int
	installed     []themes.Theme
	entries       []catalog.Entry
	system        []themes.Theme
	choice        int
	palette       string
	previewLight  bool
	busy          bool
	status        string
	screenshot    ui.Image
	sample        *greeter
	cancelPreview context.CancelFunc
	generation    uint64
	controls      []ui.Element
	boxes         map[ui.ID]ui.Rect
	captions      []ui.PaintCommand
	size          ui.Size
}

func runBrowser() int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := weld.Run(weld.Options{Title: "Waylight — Theme Manager", Width: 1040, Height: 690, MinWidth: 830, MinHeight: 600, AppID: "dev.waylight.Themes"}, func(w *weld.Window) (ui.Element, error) {
		base, err := newGreeter(w, nil, options{})
		if err != nil {
			return nil, err
		}
		b := &browser{window: w, ctx: ctx, base: base, selected: -1, choice: -1, palette: "dark", status: "Preview uses sample accounts. It does not change the login screen."}
		b.buildControls()
		b.loadInstalled()
		return b, nil
	})
	if err != nil {
		log.Print(err)
		return 1
	}
	return 0
}

func (b *browser) post(fn func()) {
	if err := b.window.Post(func() error { fn(); return nil }); err != nil && b.ctx.Err() == nil {
		log.Printf("browser: cannot update window: %v", err)
	}
}
func (b *browser) loadInstalled() {
	go func() {
		installed, system := themes.Installed(false), themes.Installed(true)
		roots, _ := themes.Roots(true)
		cfg, err := readThemeConfig(roots, true)
		b.post(func() {
			b.installed, b.system = installed, system
			b.choice = -1
			if b.tab == 0 {
				b.page = 0
				b.selectLocal(0)
			}
			if err != nil {
				b.status = "Cannot read system settings: " + err.Error()
			} else {
				if cfg.Palette == "light" {
					b.palette = "light"
				} else {
					b.palette = "dark"
				}
				for i, t := range system {
					if t.Name == cfg.Theme {
						b.choice = i
						if b.tab == 2 {
							b.page = i / 4
							b.selectLocal(i)
						}
						break
					}
				}
			}
		})
	}()
}
func (b *browser) refresh() {
	if b.busy {
		return
	}
	b.busy = true
	b.status = "Connecting to the theme catalog…"
	b.generation++
	b.screenshot = ui.Image{}
	go func() {
		ctx, cancel := context.WithTimeout(b.ctx, 45*time.Second)
		defer cancel()
		entries, err := catalog.List(ctx)
		b.post(func() {
			b.busy = false
			if err != nil {
				b.status = "Catalog unavailable: " + err.Error()
				return
			}
			b.entries = entries
			if b.tab != 1 {
				return
			}
			b.selected = -1
			b.page = 0
			b.screenshot = ui.Image{}
			if len(entries) > 0 {
				b.selectEntry(0)
				return
			}
			b.status = "The catalog is empty."
		})
	}()
}
func (b *browser) selectEntry(i int) {
	if i < 0 || i >= len(b.entries) {
		return
	}
	b.selected = i
	b.screenshot = ui.Image{}
	if b.cancelPreview != nil {
		b.cancelPreview()
	}
	ctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
	b.cancelPreview = cancel
	b.generation++
	gen := b.generation
	entry := b.entries[i]
	b.status = "Loading screenshot…"
	go func() {
		defer cancel()
		data, err := catalog.Preview(ctx, entry)
		var img ui.Image
		if err == nil {
			img, err = ui.LoadImageFS(fstest.MapFS{"preview.png": &fstest.MapFile{Data: data}}, "preview.png")
		}
		b.post(func() {
			if gen != b.generation {
				return
			}
			if err != nil {
				b.status = "Screenshot unavailable: " + err.Error()
				return
			}
			b.screenshot = img
			b.status = "Installation requires administrator approval."
			if b.alreadyInstalled() {
				b.status = "This theme is already installed."
			}
		})
	}()
}
func (b *browser) install() {
	if b.busy || b.selected < 0 || b.selected >= len(b.entries) || b.alreadyInstalled() || b.screenshot == (ui.Image{}) {
		return
	}
	entry := b.entries[b.selected]
	b.busy = true
	b.status = "Waiting for authorization and installing " + entry.Name + "…"
	go func() {
		ctx, cancel := context.WithTimeout(b.ctx, 3*time.Minute)
		defer cancel()
		err := themeclient.Install(ctx, entry.Name, func(ctx context.Context) (map[string][]byte, error) { return catalog.Download(ctx, entry) })
		b.post(func() {
			b.busy = false
			if err != nil {
				b.status = "Install failed: " + err.Error()
			} else {
				b.status = "Installed " + entry.Name + "."
				b.loadInstalled()
			}
		})
	}()
}
func (b *browser) apply() {
	if b.busy {
		return
	}
	if b.choice < 0 || b.choice >= len(b.system) {
		b.status = "Select an installed system theme first."
		return
	}
	name, palette := b.system[b.choice].Name, b.palette
	b.busy = true
	b.status = "Waiting for authorization to apply " + name + "…"
	go func() {
		ctx, cancel := context.WithTimeout(b.ctx, 3*time.Minute)
		defer cancel()
		err := themeclient.Apply(ctx, name, palette)
		b.post(func() {
			b.busy = false
			if err != nil {
				b.status = "Apply failed: " + err.Error()
			} else {
				b.status = "Applied " + name + " (" + palette + ")."
			}
		})
	}()
}
func (b *browser) launch() {
	if b.selected < 0 || b.selected >= len(b.installed) {
		b.status = "Select an installed theme first."
		return
	}
	t, light := b.installed[b.selected], b.previewLight
	go func() {
		exe, err := os.Executable()
		if err == nil {
			args := []string{"--preview"}
			if t.Dir != "" {
				args = append(args, "--theme-dir", t.Dir)
			} else {
				args = append(args, "--builtin-prism")
			}
			if light {
				args = append(args, "--light")
			}
			cmd := exec.Command(exe, args...)
			err = cmd.Start()
			if err == nil {
				go cmd.Wait()
			}
		}
		b.post(func() {
			if err != nil {
				b.status = "Cannot launch preview: " + err.Error()
			} else {
				b.status = "Preview launched for " + t.Name + "."
			}
		})
	}()
}
func (b *browser) alreadyInstalled() bool {
	return b.selected >= 0 && b.selected < len(b.entries) && slices.ContainsFunc(b.system, func(t themes.Theme) bool { return t.Name == b.entries[b.selected].Name })
}

func (b *browser) selectLocal(i int) {
	list := b.installed
	if b.tab == 2 {
		list = b.system
	}
	if i < 0 || i >= len(list) {
		return
	}
	if b.tab == 2 {
		b.choice = i
	} else {
		b.selected = i
	}
	b.generation++
	gen := b.generation
	opt := options{themeDir: list[i].Dir, real: b.tab == 2}
	b.sample = nil
	go func() {
		p, err := greeterWithImages(nil, nil, opt, b.base.images)
		b.post(func() {
			if b.generation != gen {
				return
			}
			if err != nil {
				b.status = err.Error()
				return
			}
			b.sample = p
			b.syncPalette()
		})
	}()
}

func (b *browser) syncPalette() {
	light := b.previewLight
	if b.tab == 2 {
		light = b.palette == "light"
	}
	if b.sample != nil && b.sample.light != light {
		b.sample.switchTheme()
	}
}

func (b *browser) changeTab(tab int) {
	if b.cancelPreview != nil {
		b.cancelPreview()
	}
	b.tab, b.page, b.selected, b.status = tab, 0, -1, ""
	b.generation++
	b.screenshot, b.sample = ui.Image{}, nil
	switch tab {
	case 0:
		b.selectLocal(0)
	case 1:
		if len(b.entries) == 0 {
			b.refresh()
		} else {
			b.selectEntry(0)
		}
	case 2:
		if b.choice >= 0 {
			b.page = b.choice / 4
			b.selectLocal(b.choice)
		}
	}
}

func (b *browser) selectFirstOnPage() {
	if b.tab == 1 {
		b.selectEntry(b.page * 4)
	} else {
		b.selectLocal(b.page * 4)
	}
}

// Weld tracks the identity and order of all controls, including hidden rows.
func (b *browser) buildControls() {
	add := func(id ui.ID, label string, action func()) {
		x := widget.NewButton(id, label, widget.DefaultStyle(), func() {
			if !b.busy || id == "tab0" || id == "tab2" {
				action()
				b.syncPalette()
			}
		})
		x.SetAccessibleName(label)
		b.controls = append(b.controls, x)
	}
	for i, label := range []string{"Installed", "Online", "Configuration"} {
		add(ui.ID(fmt.Sprintf("tab%d", i)), label, func() { b.changeTab(i) })
	}
	add("previous", "Previous page", func() {
		if b.page > 0 {
			b.page--
			b.selectFirstOnPage()
		}
	})
	add("next", "Next page", func() {
		n := len(b.installed)
		if b.tab == 1 {
			n = len(b.entries)
		}
		if b.tab == 2 {
			n = len(b.system)
		}
		if (b.page+1)*4 < n {
			b.page++
			b.selectFirstOnPage()
		}
	})
	for row := range 4 {
		add(ui.ID(fmt.Sprintf("row%d", row)), "Theme", func() {
			i := b.page*4 + row
			if b.tab == 1 {
				b.selectEntry(i)
			} else {
				b.selectLocal(i)
			}
		})
	}
	add("light", "Light", func() {
		if b.tab == 2 {
			b.palette = "light"
		} else {
			b.previewLight = true
		}
	})
	add("dark", "Dark", func() {
		if b.tab == 2 {
			b.palette = "dark"
		} else {
			b.previewLight = false
		}
	})
	add("action", "Theme action", func() {
		switch b.tab {
		case 0:
			b.launch()
		case 1:
			b.install()
		case 2:
			b.apply()
		}
	})
	add("refresh", "Refresh catalog", b.refresh)
}
