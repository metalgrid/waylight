package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
)

type denyingAuthority struct{ subjects chan subject }

func (a *denyingAuthority) CheckAuthorization(s subject, action string, details map[string]string, flags uint32, cancel string) (authorization, *dbus.Error) {
	a.subjects <- s
	return authorization{Authorized: false, Details: map[string]string{}}, nil
}

func TestPrivateBusDeniedPreservesFiles(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "dbus-daemon", "--session", "--print-address=1", "--nofork")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	address, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	address = strings.TrimSpace(address)
	server, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	for _, name := range []string{busName, "org.freedesktop.PolicyKit1"} {
		r, e := server.RequestName(name, dbus.NameFlagDoNotQueue)
		if e != nil || r != dbus.RequestNameReplyPrimaryOwner {
			t.Fatalf("name %s: %v %v", name, r, e)
		}
	}
	root := t.TempDir()
	store := filepath.Join(root, "store")
	cfg := filepath.Join(root, "config")
	if err = os.MkdirAll(filepath.Join(store, "aurora"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(cfg, 0755); err != nil {
		t.Fatal(err)
	}
	themeFile := filepath.Join(store, "aurora", "base.css")
	configFile := filepath.Join(cfg, "weld.json")
	for _, p := range []string{themeFile, configFile} {
		if err = os.WriteFile(p, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	svc := &service{bus: server, tickets: make(map[string]ticket), storeDir: store, configDir: cfg}
	authority := &denyingAuthority{subjects: make(chan subject, 2)}
	if err = server.Export(svc, busPath, busName); err != nil {
		t.Fatal(err)
	}
	if err = server.Export(authority, "/org/freedesktop/PolicyKit1/Authority", "org.freedesktop.PolicyKit1.Authority"); err != nil {
		t.Fatal(err)
	}
	client, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	obj := client.Object(busName, busPath)
	if err = obj.Call(busName+".AuthorizeInstall", 0, "aurora").Err; err == nil {
		t.Fatal("authorization unexpectedly allowed")
	}
	if err = obj.Call(busName+".Apply", 0, "aurora", "dark").Err; err == nil {
		t.Fatal("apply unexpectedly allowed")
	}
	for range 2 {
		sub := <-authority.subjects
		name, ok := sub.Details["name"]
		if sub.Kind != "system-bus-name" || !ok || name.Value() != client.Names()[0] {
			t.Fatalf("wrong polkit subject: %#v client=%v", sub, client.Names())
		}
	}
	for _, p := range []string{themeFile, configFile} {
		data, e := os.ReadFile(p)
		if e != nil || string(data) != "original" {
			t.Fatalf("%s changed: %q %v", p, data, e)
		}
	}
	if err := svc.install("aurora", map[string][]byte{"base.css": []byte("replacement")}); err == nil {
		t.Fatal("overwrote installed theme")
	}
	data, err := os.ReadFile(themeFile)
	if err != nil || string(data) != "original" {
		t.Fatalf("installed theme changed: %q %v", data, err)
	}
}
