package web

import "embed"

// StaticFS embeds the Pixel KVM web client assets into the compiled Go binary.
//
//go:embed index.html styles.css app.js
var StaticFS embed.FS
