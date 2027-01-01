package main

import (
	"errors"
	"os"
	"path/filepath"
)

const usage = `waylight-weld [--preview] [--theme-dir /absolute/directory] [--light]
waylight-weld --browser
waylight-weld --real [--state-dir /private/directory] [--theme-dir /absolute/directory] [--light]
Preview is the default. Real mode requires an absolute GREETD_SOCK.`

type options struct {
	light, real, help, browser, builtin bool
	socket, stateDir, themeDir          string
}

func parseOptions(args []string) (options, error) {
	var o options
	seen := make(map[string]bool)
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "-light" {
			arg = "--light"
		}
		if seen[arg] {
			return options{}, errors.New("duplicate option")
		}
		seen[arg] = true
		switch arg {
		case "--help", "-h":
			o.help = true
		case "--light":
			o.light = true
		case "--builtin-prism":
			o.builtin = true
		case "--browser":
			o.browser = true
		case "--preview":
		case "--real":
			o.real = true
		case "--theme-dir":
			if len(args) == 0 || !filepath.IsAbs(args[0]) || filepath.Clean(args[0]) != args[0] {
				return options{}, errors.New("--theme-dir requires an absolute, clean directory path")
			}
			o.themeDir = args[0]
			args = args[1:]
		case "--state-dir":
			if len(args) == 0 || !filepath.IsAbs(args[0]) || filepath.Clean(args[0]) != args[0] {
				return options{}, errors.New("--state-dir requires an absolute, clean directory path")
			}
			o.stateDir = args[0]
			args = args[1:]
		default:
			return options{}, errors.New("unknown option")
		}
	}
	if o.help {
		return options{help: true}, nil
	}
	if o.builtin && (!seen["--preview"] || o.real || o.themeDir != "") {
		return options{}, errors.New("--builtin-prism requires preview without --theme-dir")
	}
	if o.browser && len(seen) != 1 {
		return options{}, errors.New("--browser does not take greeter options")
	}
	if !o.real {
		if o.stateDir != "" {
			return options{}, errors.New("preview cannot use --state-dir")
		}
		return o, nil
	}
	if seen["--preview"] {
		return options{}, errors.New("choose either --real or --preview")
	}
	o.socket = os.Getenv("GREETD_SOCK")
	if !filepath.IsAbs(o.socket) {
		return options{}, errors.New("--real requires an absolute GREETD_SOCK")
	}
	return o, nil
}
