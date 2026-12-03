package api

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// testStatic stands in for web/dist, so these tests don't depend on the
// frontend having been built.
var testStatic = fstest.MapFS{
	"index.html":              {Data: []byte("<!doctype html><title>Encomendas</title>")},
	"manifest.webmanifest":    {Data: []byte(`{"name":"Encomendas"}`)},
	"assets/index-abc123.js":  {Data: []byte("console.log(1)")},
	"assets/index-abc123.css": {Data: []byte("body{}")},
}

func TestRootServesIndexHTML(t *testing.T) {
	app := newTestApp(t)
	rec := app.do("GET", "/", nil)
	expectStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "<title>Encomendas</title>") {
		t.Errorf("body = %q", rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", got)
	}
}

func TestHashedAssetsAreCachedForever(t *testing.T) {
	app := newTestApp(t)
	rec := app.do("GET", "/assets/index-abc123.js", nil)
	expectStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Errorf("Cache-Control = %q, want immutable", got)
	}
}

func TestManifestContentType(t *testing.T) {
	app := newTestApp(t)
	rec := app.do("GET", "/manifest.webmanifest", nil)
	expectStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Content-Type"); got != "application/manifest+json" {
		t.Errorf("Content-Type = %q", got)
	}
}

func TestUnknownAPIPathIsJSON404(t *testing.T) {
	app := newTestApp(t)
	rec := app.do("GET", "/api/nope", nil)
	expectStatus(t, rec, http.StatusNotFound)
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}

func TestMissingStaticFileIs404(t *testing.T) {
	app := newTestApp(t)
	expectStatus(t, app.do("GET", "/nope.png", nil), http.StatusNotFound)
}
