package swagger

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed docs/api.swagger.json public
var files embed.FS

func Handler() http.Handler {
	public, _ := fs.Sub(files, "public")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		const header = "Content-Security-Policy"
		if policy := w.Header().Get(header); policy != "" {
			w.Header().Set(header, strings.Replace(policy, "style-src 'self';", "style-src 'self' 'unsafe-inline';", 1))
		}
		http.ServeFileFS(w, r, public, "index.html")
	})
	mux.HandleFunc("GET /api.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		http.ServeFileFS(w, r, files, "docs/api.swagger.json")
	})
	mux.Handle("/", http.FileServerFS(public))
	return mux
}
