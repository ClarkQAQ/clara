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
		Groups []struct {
			Entries []struct {
				Emoji string
			}
		}
		Aliases map[string]string
	}
	if err := json.Unmarshal(catalog, &data); err != nil {
		panic(err)
	}
	for _, group := range data.Groups {
		for _, entry := range group.Entries {
			data.Aliases[entry.Emoji] = entry.Emoji
		}
	}
	return data.Aliases
}

// Canonical returns the fully qualified form of a supported emoji sequence.
func Canonical(value string) (string, bool) {
	value, ok := canonical[value]
	return value, ok
}
