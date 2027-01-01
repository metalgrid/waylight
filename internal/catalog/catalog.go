// Package catalog downloads and verifies the public theme catalog and its assets.
package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/metalgrid/waylight/internal/themes"
)

const (
	catalogURL     = "https://raw.githubusercontent.com/metalgrid/waylight-themes/main/"
	catalogLimit   = 1 << 20
	cssLimit       = themes.MaxCSS
	imageLimit     = themes.MaxWallpaper
	requestTimeout = 30 * time.Second
)

// Entry describes one theme and the expected SHA-256 of every downloaded asset.
type Entry struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Version     string            `json:"version"`
	Files       map[string]string `json:"files"`
	Preview     string            `json:"preview"`
}

type document struct {
	Version int     `json:"version"`
	Themes  []Entry `json:"themes"`
}

type client struct {
	base *url.URL
	http *http.Client
}

func productionClient() *client {
	base, _ := url.Parse(catalogURL)
	return &client{base: base, http: &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.Host != base.Host {
			return errors.New("catalog: unsafe redirect")
		}
		return nil
	}}}
}

// List fetches and validates the catalog. No partially valid catalog is returned.
func List(ctx context.Context) ([]Entry, error) { return productionClient().list(ctx) }

// Preview downloads a verified PNG preview.
func Preview(ctx context.Context, e Entry) ([]byte, error) { return productionClient().preview(ctx, e) }

// Download fetches, verifies, and validates all theme files without writing them.
func Download(ctx context.Context, e Entry) (map[string][]byte, error) {
	return productionClient().download(ctx, e)
}

func (c *client) get(ctx context.Context, path string, limit int64) ([]byte, error) {
	u := c.base.ResolveReference(&url.URL{Path: path})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("catalog: create request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("catalog: fetch %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog: fetch %s: HTTP %s", path, resp.Status)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("catalog: %s exceeds size limit", path)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("catalog: read %s: %w", path, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("catalog: %s exceeds size limit", path)
	}
	return b, nil
}

func (c *client) list(ctx context.Context) ([]Entry, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	b, err := c.get(ctx, "catalog.json", catalogLimit)
	if err != nil {
		return nil, err
	}
	var doc document
	if err := json.Unmarshal(b, &doc, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("catalog: invalid document: %w", err)
	}
	if doc.Version != 1 || doc.Themes == nil {
		return nil, errors.New("catalog: unsupported or incomplete document")
	}
	seen := make(map[string]bool)
	for _, e := range doc.Themes {
		if err := validateEntry(e); err != nil {
			return nil, err
		}
		if seen[e.Name] {
			return nil, fmt.Errorf("catalog: duplicate theme %q", e.Name)
		}
		seen[e.Name] = true
	}
	return doc.Themes, nil
}

func validHash(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validateEntry(e Entry) error {
	if !themes.ValidName(e.Name) {
		return fmt.Errorf("catalog: invalid theme name %q", e.Name)
	}
	if strings.TrimSpace(e.Version) == "" || len(e.Version) > 128 || len(e.Description) > 4096 {
		return fmt.Errorf("catalog: invalid metadata for %q", e.Name)
	}
	if !validHash(e.Preview) {
		return fmt.Errorf("catalog: invalid preview hash for %q", e.Name)
	}
	if len(e.Files) == 0 {
		return fmt.Errorf("catalog: no files for %q", e.Name)
	}
	for name, hash := range e.Files {
		switch name {
		case "base.css", "dark.css", "light.css", "wallpaper.png", "wallpaper.jpg":
		default:
			return fmt.Errorf("catalog: invalid filename %q", name)
		}
		if !validHash(hash) {
			return fmt.Errorf("catalog: invalid hash for %q", name)
		}
	}
	for _, name := range []string{"base.css", "dark.css", "light.css"} {
		if _, ok := e.Files[name]; !ok {
			return fmt.Errorf("catalog: missing %s for %q", name, e.Name)
		}
	}
	if _, png := e.Files["wallpaper.png"]; png {
		if _, jpg := e.Files["wallpaper.jpg"]; jpg {
			return fmt.Errorf("catalog: multiple wallpapers for %q", e.Name)
		}
	}
	return nil
}

func (c *client) asset(ctx context.Context, e Entry, name, hash string, limit int64) ([]byte, error) {
	b, err := c.get(ctx, "themes/"+e.Name+"/"+name, limit)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), hash) {
		return nil, fmt.Errorf("catalog: SHA-256 mismatch for %s", name)
	}
	return b, nil
}

func (c *client) preview(ctx context.Context, e Entry) ([]byte, error) {
	if err := validateEntry(e); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	b, err := c.asset(ctx, e, "preview.png", e.Preview, imageLimit)
	if err != nil {
		return nil, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, errors.New("catalog: invalid or oversized preview PNG")
	}
	if _, err := png.Decode(bytes.NewReader(b)); err != nil {
		return nil, fmt.Errorf("catalog: invalid preview PNG: %w", err)
	}
	return b, nil
}

func (c *client) download(ctx context.Context, e Entry) (map[string][]byte, error) {
	if err := validateEntry(e); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	names := make([]string, 0, len(e.Files))
	for name := range e.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		limit := int64(cssLimit)
		if strings.HasPrefix(name, "wallpaper.") {
			limit = imageLimit
		}
		b, err := c.asset(ctx, e, name, e.Files[name], limit)
		if err != nil {
			return nil, err
		}
		files[name] = b
	}
	if err := themes.Validate(files); err != nil {
		return nil, fmt.Errorf("catalog: invalid theme: %w", err)
	}
	return files, nil
}
