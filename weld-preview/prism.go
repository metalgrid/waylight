package main

import (
	"slices"

	"github.com/metalgrid/weld/ui"
	"github.com/metalgrid/weld/ui/widget"
)

func expand(b ui.Rect, n float32) ui.Rect {
	return ui.Rect{X: b.X - n, Y: b.Y - n, Width: b.Width + 2*n, Height: b.Height + 2*n}
}
func round(ctx *ui.PaintContext, b ui.Rect, r float32, c ui.Color) {
	ctx.Add(ui.PaintCommand{Type: ui.PaintRoundedRect, Rect: b, RoundedRect: ui.RoundedRect{Radius: r}, Color: c})
}

// Paint CSS effects in the same order as the built-in controls.
func surface(ctx *ui.PaintContext, b ui.Rect, style widget.ResolvedStyle) {
	radius, _ := style.Radius()
	if shadow, _ := style.Shadow(); shadow != nil {
		color, _ := style.ShadowColor()
		shadow.Radius = radius
		ctx.Add(ui.PaintCommand{Type: ui.PaintShadow, Rect: b, Color: color, Shadow: *shadow})
	}
	if width, _ := style.BorderWidth(); width > 0 {
		width = min(width, b.Width/2, b.Height/2)
		color, _ := style.BorderColor()
		round(ctx, b, radius, color)
		b = expand(b, -width)
		radius = max(0, radius-width)
	}
	if color, ok := style.Fill(); ok {
		round(ctx, b, radius, color)
	}
	if gradient, _ := style.Gradient(); gradient != nil {
		ctx.Add(ui.PaintCommand{Type: ui.PaintGradient, Rect: b, RoundedRect: ui.RoundedRect{Radius: radius}, Gradient: *gradient})
	}
}

func flags(state ui.StateMetadata) widget.StyleState {
	var result widget.StyleState
	if state.Focus {
		result |= widget.StyleFocus
	}
	if state.Hover {
		result |= widget.StyleHover
	}
	if state.Active {
		result |= widget.StyleActive
	}
	return result
}

type paintStyles struct{ widget.StyleFrame }

func (f paintStyles) draw(ctx *ui.PaintContext, b ui.Rect, key string, state widget.StyleState) {
	style, _ := f.Lookup(key, state)
	surface(ctx, b, style)
}

func (p *greeter) Paint(ctx *ui.PaintContext) {
	// Cage may resize the SDL surface before the first buffer is presented.
	// Invalidate once after presentation to pick up the configured output.
	if !p.firstFrame && p.window != nil {
		p.firstFrame = true
		p.post(func() {})
	}
	w, h := p.size.Width, p.size.Height
	size := p.wallpaper.Size()
	iw, ih := float32(size.X), float32(size.Y)
	scale := max(w/iw, h/ih)
	ctx.DrawImage(p.wallpaper, centered(w/2, h/2, iw*scale, ih*scale))
	f := paintStyles{p.theme.Styles()}
	screen := ui.Rect{Width: w, Height: h}
	f.draw(ctx, screen, "wallpaper", 0)
	if p.confirm != "" {
		f.draw(ctx, screen, "veil", 0)
	}
	f.draw(ctx, p.panel, "panel", 0)
	body, _ := f.Part("panel", "body", 0)
	surface(ctx, expand(p.panel, -1), body)
	if p.confirm == "" {
		f.draw(ctx, centered(w/2, p.panel.Y+148, p.panel.Width-56, 1), "divider", 0)
	}
	for _, child := range p.controls {
		id := child.ID()
		b, ok := p.boxes[id]
		if !ok || id == "session" {
			continue
		}
		if id == "notice" {
			p.paintWidget(ctx, child)
		} else if button, ok := child.(*widget.Button); ok {
			ctx.ReportAccessibilityBounds(id, b)
			p.paintButton(f, ctx, id, b, button.StateMetadata())
		} else {
			p.paintField(f, ctx, child, b)
		}
	}
	for _, caption := range p.captions {
		ctx.Add(caption)
	}
	// The open menu must cover the clock and receive the first pointer hit.
	if b, ok := p.boxes["session"]; ok {
		p.paintField(f, ctx, p.controls[0], b)
	}
}

func (p *greeter) paintField(f paintStyles, ctx *ui.PaintContext, child ui.Element, b ui.Rect) {
	state := child.(interface{ StateMetadata() ui.StateMetadata }).StateMetadata()
	if state.Focus {
		f.draw(ctx, expand(b, 4), "field-halo", 0)
	}
	f.draw(ctx, expand(b, 1), "field-edge", flags(state))
	p.paintWidget(ctx, child)
}

func (p *greeter) paintButton(f paintStyles, ctx *ui.PaintContext, id ui.ID, b ui.Rect, state ui.StateMetadata) {
	x, y := b.X+b.Width/2, b.Y+b.Height/2
	if state.Focus {
		f.draw(ctx, expand(b, 3), "focus-ring", 0)
	}
	st := flags(state)
	if i := slices.IndexFunc(p.tiles, func(t tile) bool { return t.id == id }); i >= 0 {
		if i == p.selected {
			st |= widget.StyleSelected
		}
		f.draw(ctx, b, "tile", st)
		f.draw(ctx, centered(x, y-13, 60, 60), "avatar", 0)
		icon := centered(x, y-13, 56, 56)
		if p.tiles[i].picture == (ui.Image{}) {
			face, _ := f.Part("avatar", "face", 0)
			surface(ctx, icon, face)
		} else {
			ctx.DrawImage(p.tiles[i].picture, icon)
		}
		return
	}
	key := "control"
	if id == "submit" || id == "continue" || id == "yes" {
		key = "primary"
	}
	f.draw(ctx, b, key, st)
	if id == "outcome" {
		dot := "success"
		if p.fail {
			dot = "failure"
		}
		f.draw(ctx, centered(x-63, y, 9, 9), dot, 0)
	}
	if i := slices.Index(actions, string(id)); i >= 0 {
		key := []string{"sleep", "restart", "power"}[i]
		if p.light {
			key += "-light"
		}
		ctx.DrawImage(p.images[key], centered(x-40, y, 19, 19))
	}
}
