// Package emoji normalizes Unicode emoji sequences using the embedded catalog.
package emoji

import (
	_ "embed"
	"encoding/json"
)

//go:embed catalog.json
var catalog []byte

var canonical = loadCatalog()

func loadCatalog() map[string]string {
	var data struct {
		Emoji   []string
		Aliases map[string]string
	}
	if err := json.Unmarshal(catalog, &data); err != nil {
		panic(err)
	}
	for _, value := range data.Emoji {
		data.Aliases[value] = value
	}
	return data.Aliases
}

// Canonical returns the fully qualified form of a supported emoji sequence.
func Canonical(value string) (string, bool) {
	value, ok := canonical[value]
	return value, ok
}
