package web

import (
	"embed"
	"encoding/json"
	"io/fs"
	"maps"
	"slices"
)

//go:generate bun run build

//go:embed dist
var files embed.FS

//go:embed app-routes.json
var appRouteManifest []byte

func PageRoutes() []string {
	var manifest struct {
		Pages    map[string]string `json:"pages"`
		Admin    map[string]string `json:"admin"`
		Settings map[string]string `json:"settings"`
	}
	if err := json.Unmarshal(appRouteManifest, &manifest); err != nil {
		panic(err)
	}
	routes := slices.Collect(maps.Values(manifest.Pages))
	routes = slices.AppendSeq(routes, maps.Values(manifest.Admin))
	routes = slices.AppendSeq(routes, maps.Values(manifest.Settings))
	slices.Sort(routes)
	return routes
}

func Assets() fs.FS {
	assets, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	return assets
}
