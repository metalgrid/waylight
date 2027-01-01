package main

import (
	"fmt"
	"image"
	"strings"

	"github.com/metalgrid/weld/ui"
	"github.com/metalgrid/weld/ui/widget"
)

func (*browser) ID() ui.ID { return "theme-browser" }
func (b *browser) InputChildren(yield func(ui.Element, bool) bool) {
	for _, c := range b.controls {
		_, ok := b.boxes[c.ID()]
		if !yield(c, ok) {
			return
		}
	}
}
func (b *browser) Layout(ctx *ui.LayoutContext, c ui.Constraints) (ui.Size, error) {
	b.size = c.Max
	w, h := b.size.Width, b.size.Height
	b.boxes = make(map[ui.ID]ui.Rect)
	b.captions = nil
	var measureErr error
	text := func(s string, x, y, size float32, color ui.Color) {
		if measureErr != nil {
			return
		}
		var sz ui.Size
		sz, measureErr = ctx.MeasureText(s, "", size)
		if measureErr == nil {
			b.captions = append(b.captions, ui.PaintCommand{Type: ui.PaintText, Rect: ui.Rect{X: x, Y: y - sz.Height/2, Width: sz.Width, Height: sz.Height}, Text: s, FontSize: size, Color: color})
		}
	}
	ink, muted, white := b.base.ink("panel"), b.base.ink("message"), b.base.ink("primary")
	x := float32(32)
	contentW := w - 64
	leftW := min(float32(410), contentW*.44)
	rightX := x + leftW + 24
	rightW := contentW - leftW - 24
	text("WAYLIGHT", x, 38, 19, white)
	text("Theme Manager", x+132, 38, 15, white)
	for i, label := range []string{"Installed", "Online", "Configuration"} {
		bx := x + float32(i)*150
		b.boxes[ui.ID(fmt.Sprintf("tab%d", i))] = ui.Rect{X: bx, Y: 72, Width: 140, Height: 40}
		text(label, bx+16, 92, 14, ink)
	}
	title := []string{"Installed themes", "Discover themes", "System configuration"}[b.tab]
	sub := []string{"Preview themes without changing your sign-in screen.", "Choose a theme to see its screenshot.", "Choose the theme and palette for the sign-in screen."}[b.tab]
	text(title, x+20, 153, 22, ink)
	text(shorten(sub, 83), x+20, 183, 13, muted)
	n := len(b.installed)
	if b.tab == 1 {
		n = len(b.entries)
	}
	if b.tab == 2 {
		n = len(b.system)
	}
	labels := make(map[ui.ID]string)
	for row := range 4 {
		i := b.page*4 + row
		if i >= n {
			break
		}
		y := float32(211 + row*62)
		id := ui.ID(fmt.Sprintf("row%d", row))
		b.boxes[id] = ui.Rect{X: x + 20, Y: y, Width: leftW - 40, Height: 52}
		name := ""
		detail := ""
		switch b.tab {
		case 0:
			name = b.installed[i].Name
			detail = "Personal preview"
			if b.installed[i].Dir == "" {
				detail = "Built-in"
			} else if strings.HasPrefix(b.installed[i].Dir, "/usr/") {
				detail = "System theme"
			} else if strings.HasPrefix(b.installed[i].Dir, "/var/") {
				detail = "Downloaded"
			}
		case 1:
			name = b.entries[i].Name
			detail = shorten(b.entries[i].Description, 40)
		case 2:
			name = b.system[i].Name
			detail = "System theme"
		}
		labels[id] = name
		text(shorten(strings.ToUpper(name[:1])+name[1:], 30), x+36, y+18, 15, ink)
		text(detail, x+36, y+38, 12, muted)
	}
	if n > 4 {
		b.boxes["previous"] = ui.Rect{X: x + 20, Y: 465, Width: 102, Height: 36}
		b.boxes["next"] = ui.Rect{X: x + 130, Y: 465, Width: 85, Height: 36}
		text("← Previous", x+32, 483, 13, ink)
		text("Next →", x+143, 483, 13, ink)
		text(fmt.Sprintf("%d / %d", b.page+1, (n+3)/4), x+232, 483, 13, muted)
	}
	y := min(h-114, 520)
	if b.tab == 1 {
		if b.selected >= 0 && b.selected < len(b.entries) {
			e := b.entries[b.selected]
			text(shorten(e.Name+"  ·  "+e.Version, 38), rightX, 183, 15, ink)
		}
		b.boxes["refresh"] = ui.Rect{X: rightX, Y: y, Width: 150, Height: 40}
		text("Refresh catalog", rightX+17, y+20, 14, ink)
	} else {
		b.boxes["light"] = ui.Rect{X: rightX, Y: y, Width: 88, Height: 40}
		b.boxes["dark"] = ui.Rect{X: rightX + 98, Y: y, Width: 88, Height: 40}
		text("Light", rightX+27, y+20, 14, ink)
		text("Dark", rightX+126, y+20, 14, ink)
	}
	action := []string{"Launch preview", "Install theme", "Apply to system"}[b.tab]
	if b.tab == 1 && b.alreadyInstalled() {
		action = "Installed"
	}
	ax := rightX + rightW - 182
	if b.canAct() {
		labels["action"] = action
		b.boxes["action"] = ui.Rect{X: ax, Y: y, Width: 162, Height: 40}
		text(action, ax+22, y+20, 14, white)
	} else if action == "Installed" {
		text(action, ax+60, y+20, 14, muted)
	}
	text(shorten(b.status, int((w-105)/8)), x+20, y+65, 13, muted)
	if measureErr != nil {
		return ui.Size{}, measureErr
	}
	for _, child := range b.controls {
		rect, ok := b.boxes[child.ID()]
		if !ok {
			continue
		}
		if label, ok := labels[child.ID()]; ok {
			child.(*widget.Button).SetAccessibleName(label)
		}
		size := ui.Size{Width: rect.Width, Height: rect.Height}
		if _, err := child.Layout(ctx, ui.Constraints{Min: size, Max: size}); err != nil {
			return ui.Size{}, err
		}
	}
	return b.size, nil
}
func (b *browser) Paint(ctx *ui.PaintContext) {
	w, h := b.size.Width, b.size.Height
	scale := max(w/1920, h/1200)
	ctx.DrawImage(b.base.images["sky"], centered(w/2, h/2, 1920*scale, 1200*scale))
	f := paintStyles{b.base.theme.Styles()}
	f.draw(ctx, ui.Rect{Width: w, Height: h}, "wallpaper", 0)
	panel := ui.Rect{X: 32, Y: 122, Width: w - 64, Height: min(h-138, 490)}
	f.draw(ctx, panel, "panel", 0)
	body, _ := f.Part("panel", "body", 0)
	surface(ctx, expand(panel, -1), body)
	for _, child := range b.controls {
		id := child.ID()
		rect, ok := b.boxes[id]
		if !ok {
			continue
		}
		button := child.(*widget.Button)
		ctx.ReportAccessibilityBounds(id, rect)
		state := flags(button.StateMetadata())
		if button.StateMetadata().Focus {
			f.draw(ctx, expand(rect, 3), "focus-ring", 0)
		}
		key := "control"
		if id == "action" {
			key = "primary"
		}
		if id == ui.ID(fmt.Sprintf("tab%d", b.tab)) {
			key = "primary"
		}
		for row := range 4 {
			if id == ui.ID(fmt.Sprintf("row%d", row)) {
				selected := b.selected
				if b.tab == 2 {
					selected = b.choice
				}
				if selected == b.page*4+row {
					state |= widget.StyleSelected
				}
				key = "tile"
			}
		}
		if id == "light" || id == "dark" {
			light := b.previewLight
			if b.tab == 2 {
				light = b.palette == "light"
			}
			if (id == "light") == light {
				key = "primary"
			}
		}
		f.draw(ctx, rect, key, state)
	}
	leftW := min(float32(410), (w-64)*.44)
	x := 32 + leftW + 24
	pw := w - 52 - x
	ph := min(h-114, 520) - 225
	pw = min(pw, ph*16/9)
	preview := ui.Rect{X: x, Y: 207, Width: pw, Height: pw * 9 / 16}
	if b.tab == 1 && b.screenshot != (ui.Image{}) {
		ctx.DrawImage(b.screenshot, preview)
	} else if b.tab != 1 && b.sample != nil {
		b.paintSample(ctx, preview)
	}
	for _, caption := range b.captions {
		ctx.Add(caption)
	}
}
func (b *browser) canAct() bool {
	if b.busy {
		return false
	}
	switch b.tab {
	case 0:
		return b.selected >= 0 && b.selected < len(b.installed)
	case 1:
		return b.screenshot != (ui.Image{}) && !b.alreadyInstalled()
	default:
		return b.choice >= 0 && b.choice < len(b.system)
	}
}

// Show the selected palette and wallpaper without starting another login controller.
func (b *browser) paintSample(ctx *ui.PaintContext, r ui.Rect) {
	p := b.sample
	f := paintStyles{p.theme.Styles()}
	size := p.wallpaper.Size()
	width, height := min(size.X, max(1, size.Y*16/9)), min(size.Y, max(1, size.X*9/16))
	origin := image.Pt((size.X-width)/2, (size.Y-height)/2)
	sky, err := p.wallpaper.Region(image.Rectangle{Min: origin, Max: origin.Add(image.Pt(width, height))})
	if err == nil {
		ctx.DrawImage(sky, r)
	}
	f.draw(ctx, r, "wallpaper", 0)
	x, y := r.X+r.Width/2, r.Y+r.Height/2
	panel := centered(x, y, 250, 134)
	f.draw(ctx, panel, "panel", 0)
	body, _ := f.Part("panel", "body", 0)
	surface(ctx, expand(panel, -1), body)
	for i, t := range p.tiles[:3] {
		cx := x + float32(i-1)*65
		if i == 0 {
			f.draw(ctx, centered(cx, y-22, 56, 56), "tile", widget.StyleSelected)
		}
		ctx.DrawImage(t.picture, centered(cx, y-22, 42, 42))
	}
	f.draw(ctx, centered(x, y+36, 110, 34), "primary", 0)
	ctx.Add(ui.PaintCommand{Type: ui.PaintText, Rect: centered(x, y+36, 44, 17), Text: "Sign in", FontSize: 14, Color: p.ink("primary")})
}

func (b *browser) HandleEvent(ctx *ui.EventContext, e ui.Event) bool {
	for _, child := range b.controls {
		rect, ok := b.boxes[child.ID()]
		if !ok || !rect.Contains(e.Pointer) {
			continue
		}
		e.Target = child.ID()
		e.Pointer.X -= rect.X
		e.Pointer.Y -= rect.Y
		return ctx.HandleEvent(child, e)
	}
	return false
}
func (b *browser) CursorAt(p ui.Point) ui.Cursor {
	for _, child := range b.controls {
		r, ok := b.boxes[child.ID()]
		if ok && r.Contains(p) {
			if c, ok := child.(ui.CursorProvider); ok {
				return c.CursorAt(ui.Point{X: p.X - r.X, Y: p.Y - r.Y})
			}
		}
	}
	return ui.CursorAuto
}
