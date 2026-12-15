package server

import (
	_ "embed"
	"net/http"
)

//go:embed html-preview.html
var htmlPreview []byte

func serveHTMLPreview(w http.ResponseWriter, r *http.Request) {
	const policy = "default-src 'self' https: data: blob:; script-src 'self' 'unsafe-inline' https: blob:; style-src 'self' 'unsafe-inline' https:; frame-ancestors 'self'"
	w.Header().Set("Content-Security-Policy", policy)
	serveWebContent(w, r, "text/html; charset=utf-8", htmlPreview)
}
