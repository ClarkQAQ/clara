package blob

import (
	"bytes"
	"strings"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

type frontmatter struct {
	header    string
	metadata  string
	body      string
	delimiter string
}

func splitFrontmatter(body string, limit int) frontmatter {
	first, rest, hasLines := strings.Cut(body[:min(len(body), limit)], "\n")
	delimiter := strings.TrimSpace(strings.TrimPrefix(first, "\uFEFF"))
	if !hasLines || delimiter != "---" && delimiter != "+++" {
		return frontmatter{body: body}
	}
	legacy := frontmatter{body: body}
	offset := 0
	for line := range strings.SplitSeq(rest, "\n") {
		closing := strings.TrimSpace(line)
		if closing == delimiter || delimiter == "---" && closing == "..." {
			end := len(first) + 1 + offset + len(line)
			if end < len(body) && body[end] == '\n' {
				end++
			}
			candidate := frontmatter{header: body[:end], metadata: rest[:offset], body: body[end:], delimiter: delimiter}
			if delimiter == "+++" {
				if candidate.decode(new(map[string]any)) {
					return candidate
				}
			} else if strings.HasPrefix(line, closing) {
				if legacy.header != "" && !candidate.decode(new(yaml.Node)) {
					return legacy
				}
				return candidate
			} else if legacy.header == "" {
				legacy = candidate
			}
		}
		offset += len(line) + 1
	}
	return legacy
}

func (f frontmatter) decode(target any) bool {
	switch f.delimiter {
	case "---":
		return yaml.Unmarshal([]byte(f.metadata), target) == nil
	case "+++":
		return toml.Unmarshal([]byte(f.metadata), target) == nil
	default:
		return false
	}
}

func ReadFrontmatter(body string, limit int, target any) bool {
	return splitFrontmatter(body, limit).decode(target)
}

func mapFrontmatter(raw string, limit int) (frontmatter, map[string]any) {
	document := splitFrontmatter(raw, limit)
	var fields map[string]any
	if !document.decode(&fields) {
		document = frontmatter{body: raw, delimiter: "---"}
	}
	if fields == nil {
		fields = make(map[string]any)
	}
	return document, fields
}

func encodeFrontmatter(delimiter string, fields map[string]any) (string, error) {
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
