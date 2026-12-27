// Package web holds the built panel. Without a build the directory contains only a placeholder, and
// the server says so instead of showing an empty page.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Files returns the built panel.
func Files() (fs.FS, error) { return fs.Sub(dist, "dist") }
