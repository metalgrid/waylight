package main

import (
	"testing"

	"github.com/metalgrid/waylight/internal/desktop"
	"github.com/metalgrid/waylight/internal/login"
	"github.com/metalgrid/weld/ui"
)

func TestAccountSelectionWaitsForSignInMethod(t *testing.T) {
	for _, method := range []ui.ID{"submit", "face"} {
		t.Run(string(method), func(t *testing.T) {
			s := realScreen(t)
			s.live.enrollment = desktop.FaceEvent{Available: true, Users: []string{"beta"}}
			s.click("account-1")
			if s.phase != idle || s.name.Text() != "beta" || len(s.live.commands) != 0 {
				t.Fatal("account selection must not start authentication")
			}
			s.click(method)
			cmd := s.command("begin")
			if cmd.Username != "beta" || cmd.SessionCommand != "two" || len(s.live.commands) != 0 {
				t.Fatal("expected one request for the selected account and session")
			}
		})
	}
}

func TestPasswordPromptCannotRestartForFace(t *testing.T) {
	s := realScreen(t)
	s.click("submit")
	s.command("begin")
	s.receive(login.Event{State: secret, Token: 7, Prompt: "Password:"})
	s.password.SetText("sample")
	s.live.enrollment = desktop.FaceEvent{Available: true, Users: []string{"alpha"}}
	s.layout()
	if _, ok := s.boxes["face"]; ok || s.faceOffered() {
		t.Fatal("late enrollment enabled a face restart")
	}
	s.begin(true)
	s.click("account-0")
	if s.phase != secret || len(s.live.commands) != 0 || s.live.pending != nil {
		t.Fatal("interrupted the password conversation")
	}
	s.click("submit")
	if cmd := s.command("answer"); cmd.Token != 7 || cmd.Text != "sample" {
		t.Fatal("lost the original password prompt")
	}
}
