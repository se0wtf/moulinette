package server

import "embed"

// templateFS embeds the HTML templates into the binary.
//
//go:embed templates/*.html
var templateFS embed.FS
