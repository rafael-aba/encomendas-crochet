// Package web holds the built frontend so the Go binary can serve it without
// any files next to it. backend/web/dist is written by the frontend's build
// (`npm run build` in frontend/, or `make web`).
package web

import (
	"embed"
	"io/fs"
)

// all: includes files starting with "." or "_", like the .keep placeholder
// that lets the Go code build before the frontend has been built.
//
//go:embed all:dist
var dist embed.FS

// Dist returns the built frontend with dist/ as its root.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // only fails if the embed pattern above is wrong
	}
	return sub
}
