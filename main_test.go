package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/metalgrid/weld/ui"
)

type screen struct {
	*greeter
	router ui.Router
	t      *testing.T
}

func setup(t *testing.T) *screen {
	t.Helper()
	p, err := newGreeter(nil, nil, options{})
	if err != nil {
		t.Fatal(err)
	}
	s := &screen{greeter: p, t: t}
	for _, e := range append([]ui.Element{p}, p.controls...) {
		if err := s.router.Register(e); err != nil {
			t.Fatal(err)
		}
	}
	s.layout()
	return s
}
func (s *screen) layout() {
	if _, err := s.Layout(nil, ui.Constraints{Max: ui.Size{Width: 1100, Height: 720}}); err != nil {
		s.t.Fatal(err)
	}
}
func (s *screen) send(event ui.Event) {
	s.t.Helper()
	if _, err := s.router.Route(event); err != nil {
		s.t.Fatal(err)
	}
	s.layout()
}
func (s *screen) click(id ui.ID) {
	s.t.Helper()
	b, ok := s.boxes[id]
	if !ok {
		s.t.Fatalf("%s is not visible", id)
	}
	for _, kind := range []ui.EventType{ui.EventPointerDown, ui.EventPointerUp} {
		s.send(ui.Event{Target: s.ID(), Type: kind, Pointer: ui.Point{X: b.X + b.Width/2, Y: b.Y + 16}})
	}
}
func TestClockFitsGPUFontLimit(t *testing.T) {
	s := setup(t)
	for _, scale := range []float32{1, 166.6998 / 97.2, 2, 3, 1} {
		ctx := &ui.LayoutContext{Measure: func(value, path string, size float32) (ui.Size, error) {
			if size*scale > 128 {
				return ui.Size{}, fmt.Errorf("unsupported font size %g px", size*scale)
			}
			return (*ui.LayoutContext)(nil).MeasureText(value, path, size)
		}}
		if _, err := s.Layout(ctx, ui.Constraints{Max: ui.Size{Width: 1100, Height: 720}}); err != nil {
			t.Fatalf("scale %g: %v", scale, err)
		}
		frame := ui.NewPaintContext(ui.Point{})
		s.Paint(frame)
		var largest float32
		for _, cmd := range frame.Commands() {
			if cmd.Type == ui.PaintText {
				largest = max(largest, cmd.FontSize)
			}
		}
		if largest*scale > 128 || largest*scale < 96 {
			t.Fatalf("scale %g: clock size %g physical pixels", scale, largest*scale)
		}
	}
}

func TestThemeSwitchKeepsPrompt(t *testing.T) {
	s := setup(t)
	s.session.Select(2)
	s.click("Sam")
	s.click("submit")
	s.password.SetText("sample")
	for _, light := range []bool{true, false} {
		s.click("theme")
		if s.light != light || s.phase != secret || s.name.Text() != "demo-sam" || s.session.Selected() != 2 || s.password.Text() != "sample" {
			t.Fatal("theme switch changed the prompt or selection")
		}
		ctx := ui.NewPaintContext(ui.Point{})
		s.Paint(ctx)
		for _, cmd := range ctx.Commands() {
			if strings.Contains(cmd.Text, "sample") {
				t.Fatal("theme switch exposed masked text")
			}
		}
	}
}

func TestPreview(t *testing.T) {
	s := setup(t)
	if s.selected != 0 || s.name.Text() != "demo-alex" || s.phase != idle {
		t.Fatal("preview must start with Alex selected and wait for sign-in")
	}
	if s.tiles[len(s.tiles)-1].label != "Other user" {
		t.Fatal("missing Other user label")
	}
	s.click("session")
	if !s.session.Open() {
		t.Fatal("session menu did not open")
	}
	for _, key := range []ui.Key{"ArrowDown", "Enter"} {
		s.send(ui.Event{Target: "session", Type: ui.EventKeyDown, Key: key})
	}
	if s.session.Selected() != 1 {
		t.Fatalf("session %d", s.session.Selected())
	}
	s.click("Alex")
	if s.phase != idle {
		t.Fatal("preview skipped method selection")
	}
	s.click("submit")
	if s.name.Text() != "demo-alex" || s.phase != secret {
		t.Fatal("expected Alex's password prompt")
	}
	if _, visible := s.boxes["session"]; visible {
		t.Fatal("session selector still active")
	}
	s.click("password")
	const sample = "sample-text"
	s.send(ui.Event{Target: "password", Type: ui.EventTextInput, Text: sample})
	if s.password.Text() != sample {
		t.Fatal("input not received")
	}
	ctx := ui.NewPaintContext(ui.Point{})
	s.Paint(ctx)
	for _, cmd := range ctx.Commands() {
		if strings.Contains(cmd.Text, sample) {
			t.Fatal("password visible in paint commands")
		}
	}
	s.click("submit")
	if s.phase != waiting || s.password.Text() != "" {
		t.Fatal("answer not cleared on submit")
	}
	s.finish(s.attempt)
	s.layout()
	if s.phase != result || !strings.Contains(s.message, demoSessions[1]) {
		t.Fatal(s.message)
	}
	s.click("continue")
	s.click("other-user")
	s.click("submit")
	if s.phase != idle {
		t.Fatal("accepted an empty username")
	}
	s.click("outcome")
	s.click("username")
	s.send(ui.Event{Target: "username", Type: ui.EventTextInput, Text: "guest"})
	s.click("submit")
	s.click("submit")
	s.finish(s.attempt)
	if !strings.Contains(s.message, "failed") {
		t.Fatal(s.message)
	}
}
func TestSwitchAndCancel(t *testing.T) {
	s := setup(t)
	s.click("Sam")
	s.click("submit")
	s.password.SetText("sample")
	s.click("Lee")
	if s.password.Text() != "" || s.name.Text() != "demo-lee" {
		t.Fatal("user switch retained input")
	}
	s.click("submit")
	s.click("submit")
	old := s.attempt
	s.click("cancel")
	s.click("Robin")
	s.click("submit")
	s.click("submit")
	s.finish(old)
	if s.phase != waiting {
		t.Fatal("stale completion changed new attempt")
	}
	s.click("Restart")
	s.click("no")
	s.click("Shut Down")
	s.click("yes")
	if s.phase != idle || s.confirm != "" || !strings.Contains(s.message, "simulated") {
		t.Fatal(s.message)
	}
}
