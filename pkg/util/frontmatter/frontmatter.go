// Package frontmatter parses and encodes YAML and TOML document headers.
package frontmatter

import (
	"bytes"
	"strings"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// Document retains the original header, including its delimiters and line endings.
type Document struct {
	Header    string
	metadata  string
	Body      string
	Delimiter string
}

// Split inspects at most limit bytes for a YAML or TOML header.
// A missing or incomplete header leaves the entire document in Body.
func Split(body string, limit int) Document {
	first, rest, hasLines := strings.Cut(body[:max(0, min(len(body), limit))], "\n")
	delimiter := strings.TrimSpace(strings.TrimPrefix(first, "\uFEFF"))
	if !hasLines || delimiter != "---" && delimiter != "+++" {
		return Document{Body: body}
	}
	legacy := Document{Body: body}
	offset := 0
	for line := range strings.SplitSeq(rest, "\n") {
		closing := strings.TrimSpace(line)
		if closing == delimiter || delimiter == "---" && closing == "..." {
			end := len(first) + 1 + offset + len(line)
			if end < len(body) && body[end] == '\n' {
				end++
			}
			candidate := Document{Header: body[:end], metadata: rest[:offset], Body: body[end:], Delimiter: delimiter}
			if delimiter == "+++" {
				if candidate.Decode(new(map[string]any)) {
					return candidate
				}
			} else if strings.HasPrefix(line, closing) {
				if legacy.Header != "" && !candidate.Decode(new(yaml.Node)) {
					return legacy
				}
				return candidate
			} else if legacy.Header == "" {
				legacy = candidate
			}
		}
		offset += len(line) + 1
	}
	return legacy
}

// Decode decodes the header into target.
func (f Document) Decode(target any) bool {
	switch f.Delimiter {
	case "---":
		return yaml.Unmarshal([]byte(f.metadata), target) == nil
	case "+++":
		return toml.Unmarshal([]byte(f.metadata), target) == nil
	default:
		return false
	}
}

// Parse returns editable fields. If the document cannot be decoded, the
// original text stays in Body and a new header will use YAML.
func Parse(raw string, limit int) (Document, map[string]any) {
	document := Split(raw, limit)
	var fields map[string]any
	if !document.Decode(&fields) {
		document = Document{Body: raw, Delimiter: "---"}
	}
	if fields == nil {
		fields = make(map[string]any)
	}
	return document, fields
}

// Encode serializes a header with delimiters and a final newline.
func Encode(delimiter string, fields map[string]any) (string, error) {
	var buf bytes.Buffer
	if delimiter == "+++" {
		if err := toml.NewEncoder(&buf).Encode(fields); err != nil {
			return "", err
		}
	} else {
		content, err := yaml.Marshal(fields)
		if err != nil {
			return "", err
		}
		buf.Write(content)
	}
	return delimiter + "\n" + buf.String() + delimiter + "\n", nil
}
