package api

import (
	"io/fs"
	"mime"
	"net/http"
	"strings"
)

func init() {
	// Go's built-in type table doesn't know .webmanifest; without this the
	// manifest would be served as text/plain.
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// staticHandler serves the built frontend.
//
// Vite puts a content hash in every file name under /assets/, so those can
// be cached forever: a new build produces new names. Everything else
// (index.html, the manifest, icons) is revalidated on each load, so a new
// deploy shows up the next time the app is opened.
func staticHandler(files fs.FS) http.Handler {
	fileServer := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})
}
