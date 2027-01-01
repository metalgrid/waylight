package main

import (
	"strings"
	"testing"

	"github.com/metalgrid/waylight/internal/accounts"
	"github.com/metalgrid/waylight/internal/desktop"
	"github.com/metalgrid/waylight/internal/login"
	"github.com/metalgrid/waylight/internal/sessions"
	"github.com/metalgrid/weld/ui"
)

func realScreen(t *testing.T) *screen {
	t.Helper()
	b := &backend{ctx: t.Context(), commands: make(chan login.Command, 16), face: desktop.NewFace(), savedID: "two.desktop",
		desktops: []sessions.Session{{ID: "one.desktop", Name: "One", Command: "one"}, {ID: "two.desktop", Name: "Two", Command: "two"}},
		users:    []accounts.Account{{Username: "alpha", Name: "Same"}, {Username: "beta", Name: "Same"}},
	}
	p, err := newGreeter(nil, b, options{real: true})
	if err != nil {
		t.Fatal(err)
	}
	s := &screen{greeter: p, t: t}
	for _, e := range append([]ui.Element{p}, p.controls...) {
		if err := s.router.Register(e); err != nil {
			t.Fatal(err)
		}
	}
	p.receive(login.Event{State: idle})
	s.layout()
	return s
}

func (s *screen) command(kind string) login.Command {
	s.t.Helper()
	select {
	case c := <-s.live.commands:
		if c.Kind != kind {
			s.t.Fatalf("got %s, expected %s", c.Kind, kind)
		}
		return c
	default:
		s.t.Fatalf("expected %s command", kind)
		return login.Command{}
	}
}

func TestRealPromptAndFaceFallback(t *testing.T) {
	s := realScreen(t)
	if len(s.live.commands) != 0 || s.name.Text() != "alpha" || s.session.Selected() != 1 {
		t.Fatal("wrong startup selection or automatic authentication")
	}
	for _, id := range []ui.ID{"outcome", "face", "Sleep", "Restart", "Shut Down", "password", "answer"} {
		if _, ok := s.boxes[id]; ok {
			t.Fatalf("unexpected %q", id)
		}
	}
	s.live.enrollment = desktop.FaceEvent{Available: true, Users: []string{"alpha"}}
	s.layout()
	s.click("face")
	if cmd := s.command("begin"); cmd.Username != "alpha" || cmd.SessionCommand != "two" {
		t.Fatal("wrong identity or desktop")
	}
	for i, phase := range []string{secret, "visible", "info", "error"} {
		token := uint64(i + 1)
		s.receive(login.Event{State: phase, Prompt: strings.Repeat("Prompt ", 24), Token: token})
		s.layout()
		if _, ok := s.boxes["notice"]; !ok {
			t.Fatal("long prompt missing")
		}
		want := ""
		switch phase {
		case secret:
			s.password.SetText("synthetic")
			want = "synthetic"
		case "visible":
			s.answer.SetText("visible text")
			want = "visible text"
		}
		s.layout()
		frame := ui.NewPaintContext(ui.Point{})
		s.Paint(frame)
		for _, cmd := range frame.Commands() {
			if strings.Contains(cmd.Text, "synthetic") {
				t.Fatal("unmasked secret")
			}
		}
		if phase == "error" || phase == "info" {
			s.click("continue")
		} else {
			s.click("submit")
		}
		s.submit()
		if c := s.command("answer"); c.Token != token || c.Text != want || len(s.live.commands) != 0 || s.password.Text() != "" || s.answer.Text() != "" {
			t.Fatal("answer mismatch or replay")
		}
	}
}

func TestRealSwitchRequiresConfirmedCleanup(t *testing.T) {
	s := realScreen(t)
	s.click("account-0")
	s.click("submit")
	s.command("begin")
	s.receive(login.Event{State: secret, Token: 1})
	s.password.SetText("synthetic")
	s.layout()
	s.click("other-user")
	s.click("account-1")
	s.command("cancel")
	s.receive(login.Event{State: secret, Token: 2})
	if s.password.Text() != "" || s.phase != "cancelling" || len(s.live.commands) != 0 {
		t.Fatal("did not wait for cleanup")
	}
	s.receive(login.Event{State: idle})
	if s.name.Text() != "beta" || len(s.live.commands) != 0 {
		t.Fatal("account switch must wait for an explicit sign-in")
	}
	s.layout()
	s.click("submit")
	if c := s.command("begin"); c.Username != "beta" {
		t.Fatal("last intention lost")
	}
	s.choose(0)
	s.command("cancel")
	s.receive(login.Event{State: "starting"})
	s.receive(login.Event{State: "cancelling"})
	s.choose(0)
	s.receive(login.Event{State: idle})
	if len(s.live.commands) != 0 {
		t.Fatal("replayed a switch after start")
	}
}

func TestRealPowerAndDisconnect(t *testing.T) {
	s := realScreen(t)
	s.live.capabilities = 2
	s.layout()
	s.click("submit")
	s.command("begin")
	s.click("Restart")
	s.command("cancel")
	if s.confirm != "" {
		t.Fatal("power dialog before cleanup")
	}
	s.receive(login.Event{State: idle})
	s.layout()
	s.click("no")
	if s.phase != idle || s.confirm != "" {
		t.Fatal("confirmation not dismissed")
	}
	s.click("submit")
	s.command("begin")
	s.click("account-1")
	s.command("cancel")
	s.receive(login.Event{State: "disconnected", Message: "Unknown outcome"})
	s.layout()
	s.submit()
	s.choose(0)
	s.requestPower(1)
	if s.live.pending != nil || len(s.live.commands) != 0 || s.phase != "disconnected" {
		t.Fatal("disconnected greeter permitted action")
	}
}

func TestNoSessionsDisablesSubmission(t *testing.T) {
	b := &backend{commands: make(chan login.Command, 1)}
	p, err := newGreeter(nil, b, options{real: true})
	if err != nil {
		t.Fatal(err)
	}
	p.receive(login.Event{State: idle})
	p.submit()
	if _, err := p.Layout(nil, ui.Constraints{Max: ui.Size{Width: 640, Height: 580}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.boxes["submit"]; ok || len(b.commands) != 0 {
		t.Fatal("allowed login without sessions")
	}
}
