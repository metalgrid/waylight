package main

import (
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestTicketBindingAndConsumption(t *testing.T) {
	s := &service{tickets: map[string]ticket{"key": {sender: dbus.Sender(":1.1"), name: "aurora", expires: time.Now().Add(time.Minute)}}}
	if err := s.Install(":1.2", "aurora", "key", nil); err == nil {
		t.Fatal("accepted another sender")
	}
	if _, ok := s.tickets["key"]; !ok {
		t.Fatal("another sender consumed the ticket")
	}
	if err := s.Install(":1.1", "other", "key", nil); err == nil {
		t.Fatal("accepted another theme")
	}
	if _, ok := s.tickets["key"]; ok {
		t.Fatal("failed bound attempt did not consume ticket")
	}
	if err := s.Install(":1.1", "aurora", "key", nil); err == nil {
		t.Fatal("accepted reused ticket")
	}
}

func TestExpiredTicketAndReservedName(t *testing.T) {
	s := &service{tickets: map[string]ticket{"old": {sender: ":1.1", name: "aurora", expires: time.Now().Add(-time.Second)}}}
	if err := s.Install(":1.1", "aurora", "old", nil); err == nil {
		t.Fatal("accepted expired ticket")
	}
	if err := s.install("prism", nil); err == nil || !strings.Contains(err.Error(), "already installed") {
		t.Fatalf("embedded prism not reserved: %v", err)
	}
}

func TestRejectUntrustedInstalledDirectory(t *testing.T) {
	if err := validateInstalled(t.TempDir()); err == nil {
		t.Fatal("accepted an untrusted or incomplete theme")
	}
}
