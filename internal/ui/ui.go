// Package ui embeds the Meguri dashboard (v0.3.0): a chat-first,
// single-page vanilla-JS app served by the binary. No framework, no
// build step — the files in this package are the whole frontend.
// Served at / by both the v0.2.1 server (internal/server) and the
// v0.3.0 serve3 server; the UI talks to /api/v3, which only serve3
// provides, so on the old server it shows an honest load error.
package ui

import "embed"

//go:embed index.html styles.css i18n.js app.js icons fonts
var FS embed.FS
