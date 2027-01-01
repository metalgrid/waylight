package main

import (
	"testing"

	"github.com/metalgrid/waylight/internal/desktop"
	"github.com/metalgrid/waylight/internal/login"
	"github.com/metalgrid/weld/ui"
)

func passwordScreen(t *testing.T) *screen {
	t.Helper()
	s := realScreen(t)
	s.click("account-0")
	if c := s.command("begin"); c.Username != "alpha" || c.SessionCommand != "two" {
		t.Fatal("account selection did not immediately start normal sign-in")
	}
	s.receive(login.Event{State: secret, Token: 7, Prompt: "Password:"})
	s.layout()
	if _, ok := s.boxes["face"]; ok {
		t.Fatal("face action before enrollment")
	}
	s.live.enrollment = desktop.FaceEvent{Available: true, Users: []string{"alpha"}}
	s.layout()
	return s
}

func TestFaceFromPasswordWaitsForCleanup(t *testing.T) {
	s := passwordScreen(t)
	s.password.SetText("discard me")
	s.click("face")
	s.command("cancel")
	if s.password.Text() != "" || s.live.token != 0 || s.phase != "cancelling" {
		t.Fatal("old prompt or answer survived cancellation")
	}
	s.submit()
	s.receive(login.Event{State: secret, Token: 8})
	s.receive(login.Event{State: "cancelling"})
	if len(s.live.commands) != 0 {
		t.Fatal("request before confirmed cleanup")
	}
	s.receive(login.Event{State: idle})
	if c := s.command("begin"); c.Username != "alpha" || c.SessionCommand != "two" || c.Text != "" {
		t.Fatal("wrong account, session or stale answer")
	}
	s.receive(login.Event{State: secret, Token: 9, Prompt: "Password:"})
	s.layout()
	s.password.SetText("new answer")
	s.click("submit")
	if c := s.command("answer"); c.Token != 9 || c.Text != "new answer" {
		t.Fatal("password fallback failed")
	}
	s.receive(login.Event{State: secret, Token: 10, Prompt: "Second factor:"})
	s.layout()
	if _, ok := s.boxes["face"]; ok {
		t.Fatal("offered a restart after a secret was submitted")
	}
}

func TestFaceRestartCanBeAbandoned(t *testing.T) {
	for _, reason := range []string{"cancel", "agent lost", "disconnected", "switch"} {
		t.Run(reason, func(t *testing.T) {
			s := passwordScreen(t)
			s.click("face")
			s.command("cancel")
			switch reason {
			case "cancel":
				s.cancel()
			case "agent lost":
				s.live.enrollment = desktop.FaceEvent{}
			case "disconnected":
				s.receive(login.Event{State: "disconnected"})
			case "switch":
				s.click("account-1")
			}
			s.receive(login.Event{State: idle})
			if reason == "switch" && s.command("begin").Username != "beta" {
				t.Fatal("did not honor account switch")
			}
			if len(s.live.commands) != 0 || s.live.pending != nil {
				t.Fatal("unexpected restart")
			}
		})
	}
}

func TestFacePromptLayout(t *testing.T) {
	s := passwordScreen(t)
	for _, width := range []float32{540, 640, 1100} {
		if _, err := s.Layout(nil, ui.Constraints{Max: ui.Size{Width: width, Height: 720}}); err != nil {
			t.Fatal(err)
		}
		edge := s.panel.X
		for _, id := range []ui.ID{"face", "password", "submit", "cancel"} {
			r, ok := s.boxes[id]
			if !ok || r.X < edge || r.X+r.Width > s.panel.X+s.panel.Width {
				t.Fatalf("width %g: missing, overlapping or clipped %s: %+v", width, id, r)
			}
			edge = r.X + r.Width
		}
	}
}
