package main

import (
	_ "embed"
	"net/http"
)

// Self-hosted brand fonts, embedded in the binary and served from
// this app's own origin (never a third-party font CDN, per the
// Kijitech style law). Aeonik Pro Bold is the display face
// (headings, brand, prices); Figtree is the body face. The files
// live in cmd/mover/fonts/ and were copied byte for byte from the
// Intima (Aeonik) and Ifalode (Figtree) font folders.
//
//go:embed fonts/aeonik-pro-bold.woff2
var fontAeonikProBold []byte

//go:embed fonts/figtree-variable.woff2
var fontFigtreeVariable []byte

// fontHandler serves one embedded woff2 file with a long cache
// header: the bytes are baked into the binary, so they can only
// change with a new build.
func fontHandler(data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = w.Write(data)
	}
}
