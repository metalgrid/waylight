package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func fixture(t *testing.T) (Entry, map[string][]byte) {
	t.Helper()
	files := map[string][]byte{}
	hashes := map[string]string{}
	for _, name := range []string{"base.css", "dark.css", "light.css"} {
		b, err := os.ReadFile("../../theme/" + name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = b
		hashes[name] = digest(b)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	files["preview.png"] = buf.Bytes()
	return Entry{Name: "aurora", Description: "A theme", Version: "1.0.0", Files: hashes, Preview: digest(buf.Bytes())}, files
}

func fixtureClient(t *testing.T, handler http.HandlerFunc) *client {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	base, err := url.Parse(s.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	return &client{base: base, http: s.Client()}
}

func TestCatalogRoundTrip(t *testing.T) {
	e, files := fixture(t)
	doc, err := json.Marshal(document{Version: 1, Themes: []Entry{e}})
	if err != nil {
		t.Fatal(err)
	}
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/catalog.json" {
			_, _ = w.Write(doc)
			return
		}
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/themes/aurora/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	})
	entries, err := c.list(t.Context())
	if err != nil || len(entries) != 1 {
		t.Fatalf("list: %v, %v", entries, err)
	}
	b, err := c.preview(t.Context(), entries[0])
	if err != nil || !bytes.Equal(b, files["preview.png"]) {
		t.Fatalf("preview: %v", err)
	}
	got, err := c.download(t.Context(), entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !bytes.Equal(got["base.css"], files["base.css"]) {
		t.Fatal("incorrect files")
	}
}

func TestInvalidCatalog(t *testing.T) {
	e, _ := fixture(t)
	raw, _ := json.Marshal(e)
	cases := []string{
		`{"version":2,"themes":[]}`, `{"version":1}`, `{"version":1,"themes":[],"unknown":1}`,
		`{"version":1,"version":1,"themes":[]}`, `{"version":1,"themes":[]} {}`,
		`{"version":1,"themes":[` + string(raw) + `,` + string(raw) + `]}`,
		`{"version":1,"themes":[{"name":"../bad","version":"1","preview":"x","files":{}}]}`,
	}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) })
			if _, err := c.list(t.Context()); err == nil {
				t.Fatal("accepted invalid catalog")
			}
		})
	}
}

func TestAssetFailures(t *testing.T) {
	e, files := fixture(t)
	for _, tc := range []struct {
		name string
		edit func(*Entry)
		body []byte
	}{
		{"bad-name", func(e *Entry) { e.Name = "../escape" }, nil},
		{"bad-file", func(e *Entry) { e.Files["../evil"] = e.Preview }, nil},
		{"bad-hash", func(e *Entry) { e.Preview = "invalid" }, nil},
		{"mismatch", func(e *Entry) {}, []byte("wrong")},
		{"invalid-png", func(e *Entry) { e.Preview = digest([]byte("wrong")) }, []byte("wrong")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := fixture(t)
			tc.edit(&e)
			c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(tc.body) })
			if _, err := c.preview(t.Context(), e); err == nil {
				t.Fatal("accepted invalid asset")
			}
		})
	}
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("wrong")) })
	if got, err := c.download(t.Context(), e); err == nil || got != nil {
		t.Fatalf("partial download: %v, %v", got, err)
	}
	_ = files
}

func TestCancellationAndLimits(t *testing.T) {
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.list(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation: %v", err)
	}
	c = fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), catalogLimit+1))
	})
	if _, err := c.list(t.Context()); err == nil {
		t.Fatal("accepted oversized catalog")
	}
}
