package main

import (
	"time"

	"github.com/metalgrid/weld/ui"
)

func (*greeter) ID() ui.ID { return "greeter" }
func (p *greeter) InputChildren(yield func(ui.Element, bool) bool) {
	for _, child := range p.controls {
		_, visible := p.boxes[child.ID()]
		if !yield(child, visible) {
			return
		}
	}
}

func centered(x, y, w, h float32) ui.Rect {
	return ui.Rect{X: x - w/2, Y: y - h/2, Width: w, Height: h}
}

func (p *greeter) Layout(ctx *ui.LayoutContext, c ui.Constraints) (ui.Size, error) {
	p.size = c.Max
	w, h := p.size.Width, p.size.Height
	cx := w / 2
	p.boxes = make(map[ui.ID]ui.Rect)
	p.captions = p.captions[:0]
	var measureErr error
	text := func(value string, x, y, size float32, color ui.Color) {
		if measureErr != nil {
			return
		}
		// Weld limits GPU fonts in physical pixels but exposes logical sizes.
		// Try smaller clock sizes against the current display on each layout.
		var s ui.Size
		for {
			s, measureErr = ctx.MeasureText(value, "", size)
			if measureErr == nil {
				break
			}
			if size <= 32 {
				return
			}
			size = max(32, size*0.875)
		}
		p.captions = append(p.captions, ui.PaintCommand{
			Type: ui.PaintText, Rect: centered(x, y, s.Width, s.Height),
			Text: value, FontSize: size, Color: color,
		})
	}
	bright, muted := p.ink("panel"), p.ink("message")
	white := p.ink("wallpaper")
	if p.confirm != "" {
		p.panel = centered(cx, h/2, 360, 158)
		if p.live == nil {
			text("Simulate "+p.confirm+"?", cx, h/2-36, 21, bright)
			text("No system changes.", cx, h/2-6, 13, muted)
		} else {
			text(p.confirm+" this computer?", cx, h/2-24, 20, bright)
		}
		for i, id := range []ui.ID{"no", "yes"} {
			x := cx - 55 + float32(i)*110
			p.boxes[id] = centered(x, h/2+38, 98, 36)
			text([]string{"No", "Yes"}[i], x, h/2+38, 14, []ui.Color{bright, p.ink("primary")}[i])
		}
	} else {
		top := min(h*.345, h-390)
		p.panel = centered(cx, top+144, min(656, w-28), 288)
		now := time.Now()
		clock := min(100, h*.135)
		// Keep both clock lines below the session menu on short windows.
		dateY := max(86, top-153)
		clockY := (dateY + top) / 2
		clock = min(clock, max(32, (top-dateY)*0.66))
		if top >= 160 {
			text(now.Format("Monday, January 2"), cx, dateY, 20, white)
		}
		if top >= 132 {
			text(now.Format("15:04"), cx, clockY, clock, white)
		}
		theme := "Light"
		if p.light {
			theme = "Dark"
		}
		p.boxes["theme"] = centered(257, 44, 86, 40)
		text(theme, 257, 44, 14, bright)
		if p.phase == idle && len(p.sessionNames) > 0 {
			p.boxes["session"] = centered(w-148, 44, 248, 40)
		} else if i := p.session.Selected(); i >= 0 && i < len(p.sessionNames) {
			text(shorten(p.sessionNames[i], 26), w-148, 44, 14, white)
		}
		switch {
		case p.live != nil:
			text("WAYLIGHT  ·  Sign in", 113, 44, 14, white)
		case p.phase == idle:
			p.boxes["outcome"] = centered(113, 44, 178, 40)
			outcome := "Success"
			if p.fail {
				outcome = "Failure"
			}
			text("Preview: "+outcome, 122, 44, 14, bright)
		default:
			text("PREVIEW  ·  Sample only", 113, 44, 13, white)
		}
		step := min(104, (p.panel.Width-40)/float32(len(p.tiles)))
		if p.interactive() {
			for i, t := range p.tiles {
				x := cx + (float32(i)-float32(len(p.tiles)-1)/2)*step
				p.boxes[t.id] = centered(x, top+78, step-10, 108)
				text(shorten(t.label, 10), x, top+109, 14, bright)
				if t.picture == (ui.Image{}) {
					glyph := "…"
					if t.username != "" && t.label != "" {
						glyph = string([]rune(t.label)[0])
					}
					text(glyph, x, top+60, 26, bright)
				}
			}
		} else {
			text("Waylight", cx, top+78, 24, bright)
		}
		p.form(text, cx, top, bright, muted, p.ink("primary"))
		for i, label := range actions {
			if !p.canPower(i) {
				continue
			}
			x := cx + float32(i-1)*142
			p.boxes[ui.ID(label)] = centered(x, h-51, 128, 40)
			text(label, x+12, h-51, 14, bright)
		}
	}
	if measureErr != nil {
		return ui.Size{}, measureErr
	}
	for _, child := range p.controls {
		b, ok := p.boxes[child.ID()]
		if !ok {
			continue
		}
		size := ui.Size{Width: b.Width, Height: b.Height}
		bounds := ui.Constraints{Min: size, Max: size}
		if child.ID() == "session" {
			bounds.Max.Height = 220
		}
		s, err := child.Layout(ctx, bounds)
		if err != nil {
			return ui.Size{}, err
		}
		b.Height = s.Height
		p.boxes[child.ID()] = b
	}
	return p.size, nil
}

func (p *greeter) CursorAt(point ui.Point) ui.Cursor {
	for _, child := range p.controls {
		if b, ok := p.boxes[child.ID()]; ok && b.Contains(point) {
			if cursor, ok := child.(ui.CursorProvider); ok {
				return cursor.CursorAt(ui.Point{X: point.X - b.X, Y: point.Y - b.Y})
			}
		}
	}
	return ui.CursorAuto
}

func (p *greeter) paintWidget(ctx *ui.PaintContext, e ui.Element) {
	b := p.boxes[e.ID()]
	local := ctx.Child(ui.Point{X: b.X, Y: b.Y})
	e.Paint(local)
	ctx.Append(local.Commands())
}
func (p *greeter) HandleEvent(ctx *ui.EventContext, e ui.Event) bool {
	for _, child := range p.controls {
		b, ok := p.boxes[child.ID()]
		if !ok || !b.Contains(e.Pointer) {
			continue
		}
		if e.Type == ui.EventPointerDown && child.ID() != "session" {
			p.session.SetOpen(false)
		}
		e.Target = child.ID()
		e.Pointer.X -= b.X
		e.Pointer.Y -= b.Y
		return ctx.HandleEvent(child, e)
	}
	if e.Type == ui.EventPointerDown && p.session.Open() {
		p.session.SetOpen(false)
		return true
	}
	return false
}
