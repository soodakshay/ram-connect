// Package web holds the PWA's files, built into the binary.
package web

import "embed"

// Files are served at the root of the app. Patterns rather than names, so
// a feature's own script and stylesheet are picked up without an edit here.
//
//go:embed *.html *.css *.js *.json *.svg *.png
var Files embed.FS
