package main

import "testing"

func TestPreviewIgnoresSocket(t *testing.T) {
	t.Setenv("GREETD_SOCK", "/must/not/connect")
	for _, args := range [][]string{nil, {"--preview"}, {"-light"}, {"--preview", "--light"}, {"--real", "--help"}} {
		o, err := parseOptions(args)
		if err != nil || o.real || o.socket != "" || o.stateDir != "" {
			t.Fatalf("%v: unexpected mode or system access: %+v %v", args, o, err)
		}
	}
}

func TestBrowserMode(t *testing.T) {
	t.Setenv("GREETD_SOCK", "/must/not/connect")
	o, err := parseOptions([]string{"--browser"})
	if err != nil || !o.browser || o.real || o.socket != "" {
		t.Fatalf("browser mode: %+v %v", o, err)
	}
	for _, flag := range []string{"--preview", "--real", "--light", "--browser"} {
		if _, err := parseOptions([]string{"--browser", flag}); err == nil {
			t.Fatalf("accepted --browser with %s", flag)
		}
	}
}

func TestThemeDirOption(t *testing.T) {
	t.Setenv("GREETD_SOCK", "/run/test.sock")
	for _, args := range [][]string{{"--theme-dir", "/themes"}, {"--preview", "--theme-dir", "/themes"}, {"--real", "--theme-dir", "/themes"}} {
		o, err := parseOptions(args)
		if err != nil || o.themeDir != "/themes" {
			t.Fatalf("%v: %+v %v", args, o, err)
		}
	}
	for _, args := range [][]string{{"--theme-dir"}, {"--theme-dir", ""}, {"--theme-dir", "relative"}, {"--theme-dir", "/a/../b"}, {"--theme-dir", "/a", "--theme-dir", "/b"}} {
		if _, err := parseOptions(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestRealModeIsExplicit(t *testing.T) {
	for _, sock := range []string{"", "relative/socket"} {
		t.Setenv("GREETD_SOCK", sock)
		if _, err := parseOptions([]string{"--real"}); err == nil {
			t.Fatal("accepted missing or relative socket")
		}
	}
	t.Setenv("GREETD_SOCK", "/run/test.sock")
	for _, args := range [][]string{{"--preview", "--real"}, {"--real", "--builtin-prism"}, {"--preview", "--builtin-prism", "--theme-dir", "/tmp/demo"}, {"--real", "--real"}, {"--state-dir", "/tmp/demo"}, {"--real", "--state-dir"}, {"--real", "--state-dir", "relative"}, {"--real", "--state-dir", "/a/../b"}, {"--real=true"}, {"--light", "-light"}, {"--real", "unexpected"}} {
		if _, err := parseOptions(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	o, err := parseOptions([]string{"--light", "--real", "--state-dir", "/private/dir"})
	if err != nil || !o.real || !o.light || o.socket != "/run/test.sock" || o.stateDir != "/private/dir" {
		t.Fatalf("valid command: %+v %v", o, err)
	}
}
