package knowledge

import (
	"encoding/json"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/internal/selected/storage/cloud"
)

func cleanField(text string, limit int, required bool) (string, error) {
	text = strings.TrimSpace(text)
	if !utf8.ValidString(text) || len(text) > limit || strings.IndexFunc(text, unicode.IsControl) >= 0 || required && text == "" {
		return "", fs.ErrInvalid
	}
	return text, nil
}

func cleanTags(tags []string) ([]string, error) {
	if len(tags) > 20 {
		return nil, fs.ErrInvalid
	}
	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		value, err := cleanField(tag, 120, true)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	return result, nil
}

func labelFields(key string) bool {
	switch key {
	case "type", "title", "name", "description", "tags":
		return true
	}
	return false
}

func extraFields(fields map[string]any) map[string]any {
	extra := make(map[string]any)
	for k, v := range fields {
		if !labelFields(k) {
			extra[k] = v
		}
	}
	return extra
}

func documentLabels(fields map[string]any, name, kind string) Page {
	title, _ := fields["title"].(string)
	if strings.TrimSpace(title) == "" {
		title, _ = fields["name"].(string)
	}
	if strings.TrimSpace(title) == "" {
		title = path.Base(name)
		if kind != "skill" {
			title = strings.TrimSuffix(title, path.Ext(title))
		}
	}
	description, _ := fields["description"].(string)
	var tags []string
	switch list := fields["tags"].(type) {
	case []string:
		tags = list
	case []any:
		for _, tag := range list {
			if value, ok := tag.(string); ok {
				tags = append(tags, value)
			}
		}
	}
	return Page{Kind: kind, Title: title, Description: description, Tags: tags}
}

func documentName(title, kind string) (string, error) {
	if kind != "skill" {
		title += ".md"
	}
	return blob.LibraryName(title)
}

func changeLabels(fields map[string]any, current Page, title, description string, tags []string, extra *string) (map[string]any, error) {
	updated := maps.Clone(fields)
	if extra != nil && *extra != current.FrontmatterJSON {
		var values map[string]any
		if json.Unmarshal([]byte(*extra), &values) != nil || values == nil {
			return nil, fs.ErrInvalid
		}
		for key := range updated {
			if !labelFields(key) {
				delete(updated, key)
			}
		}
		for key, value := range values {
			if labelFields(key) {
				return nil, fs.ErrInvalid
			}
			updated[key] = value
		}
	}
	if title != current.Title || title == "" {
		title = strings.TrimSpace(title)
		if current.Kind != "skill" && strings.EqualFold(path.Ext(title), ".md") {
			title = strings.TrimSuffix(title, path.Ext(title))
		}
		if title == "" {
			return nil, fs.ErrInvalid
		}
		if _, err := documentName(title, current.Kind); err != nil {
			return nil, err
		}
		updated["title"] = title
		if _, hasName := updated["name"]; hasName && current.Kind == "skill" {
			updated["name"] = title
		}
	}
	if description != current.Description {
		if !utf8.ValidString(description) || strings.ContainsRune(description, 0) || len(description) > 4000 {
			return nil, fs.ErrInvalid
		}
		updated["description"] = description
	}
	if !slices.Equal(tags, current.Tags) {
		cleaned, err := cleanTags(tags)
		if err != nil {
			return nil, err
		}
		updated["tags"] = cleaned
	}
	return updated, nil
}
