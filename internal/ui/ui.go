// Package ui embeds the Meguri dashboard: a single-page vanilla-JS app
// served by the binary. No framework, no build step — the files in this
// package are the whole frontend.
package ui

import "embed"

//go:embed index.html app.js icons
var FS embed.FS
