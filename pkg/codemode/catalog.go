package codemode

import (
	"encoding/json"
	"strings"
)

// Identifier converts a host name into a JavaScript property name.
func Identifier(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || (b.Len() != 0 && r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "_"
	}
	return b.String()
}

func (t Tool) JSName() string {
	return Identifier(t.Name)
}

func catalog(tools []Tool) ([]byte, error) {
	type entry struct {
		Tool
		JS     string `json:"js"`
		Prefix string `json:"prefix,omitempty"`
	}
	out := make([]entry, 0, len(tools))
	for _, t := range tools {
		if t.Name == "codemode" || t.Name == "handoff" {
			continue
		}
		name := t.JSName()
		if i := strings.LastIndex(name, "__"); t.Namespace == "" && i > 0 {
			t.Namespace = name[:i]
		}
		var prefix string
		if t.Namespace != "" {
			prefix = Identifier(t.Namespace) + "__"
		}
		out = append(out, entry{t, name, prefix})
	}
	return json.Marshal(out)
}
