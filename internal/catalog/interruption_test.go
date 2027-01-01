package catalog

import (
	"net/http"
	"testing"
)

func TestInterruptedDownloadReturnsNoFiles(t *testing.T) {
	e, files := fixture(t)
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/themes/aurora/dark.css" {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("interrupted"))
			return
		}
		for name, b := range files {
			if r.URL.Path == "/themes/aurora/"+name {
				_, _ = w.Write(b)
				return
			}
		}
		http.NotFound(w, r)
	})
	got, err := c.download(t.Context(), e)
	if err == nil || got != nil {
		t.Fatalf("interrupted download returned %v, %v", got, err)
	}
}

func TestDownloadRejectsInvalidThemeContent(t *testing.T) {
	e, files := fixture(t)
	files["base.css"] = []byte("this is not valid CSS {")
	e.Files["base.css"] = digest(files["base.css"])
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		for name, b := range files {
			if r.URL.Path == "/themes/aurora/"+name {
				_, _ = w.Write(b)
				return
			}
		}
		http.NotFound(w, r)
	})
	got, err := c.download(t.Context(), e)
	if err == nil || got != nil {
		t.Fatalf("invalid theme returned %v, %v", got, err)
	}
}
