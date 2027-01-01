package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/metalgrid/waylight/internal/themes"
)

type themeConfig struct {
	Theme   string `json:"theme"`
	Palette string `json:"palette"`
}

func readThemeConfig(roots []string, real bool) (themeConfig, error) {
	for _, root := range roots {
		path := filepath.Join(root, "waylight", "weld.json")
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		data, err := readThemeFile(path, real, 4096)
		if err != nil {
			return themeConfig{}, err
		}
		var cfg themeConfig
		if err := json.Unmarshal(data, &cfg, json.RejectUnknownMembers(true)); err != nil {
			return themeConfig{}, fmt.Errorf("%s: %w", path, err)
		}
		if !themes.ValidName(cfg.Theme) || (cfg.Palette != "" && cfg.Palette != "light" && cfg.Palette != "dark") {
			return themeConfig{}, fmt.Errorf("%s: invalid theme name or palette", path)
		}
		return cfg, nil
	}
	return themeConfig{Theme: "prism"}, nil
}

func themeOptions(o options) options {
	if o.builtin || o.themeDir != "" {
		return o
	}
	config, data := themes.Roots(o.real)
	cfg, err := readThemeConfig(config, o.real)
	if err != nil {
		log.Printf("Cannot read theme settings. Using embedded Prism: %v", err)
		return o
	}
	o.light = o.light || cfg.Palette == "light"
	if dir := themes.Resolve(cfg.Theme, data, o.real); dir != "" {
		o.themeDir = dir
		return o
	}
	if cfg.Theme != "prism" {
		log.Printf("Theme %q not found. Using embedded Prism.", cfg.Theme)
	}
	return o
}
