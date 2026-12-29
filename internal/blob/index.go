package blob

import (
	"encoding/json"
	"maps"
	"path"
	"strings"

	"clara/pkg/util/frontmatter"

	"gopkg.in/yaml.v3"
)

const (
	documentFrontmatterLimit = 32 << 10
	documentTitleLimit       = 200
	documentDescriptionLimit = 600
	documentTagLimit         = 80
	documentTagsLimit        = 20
)

type documentLabels struct {
	Type        string   `yaml:"type,omitempty" toml:"type"`
	Name        string   `yaml:"name,omitempty" toml:"name"`
	Title       string   `yaml:"title,omitempty" toml:"title"`
	Description string   `yaml:"description,omitempty" toml:"description"`
	Tags        []string `yaml:"tags,omitempty" toml:"tags"`
}

func readDocumentLabels(body string) documentLabels {
	var meta documentLabels
	header := frontmatter.Split(body, documentFrontmatterLimit)
	if header.Header == "" {
		return documentLabels{}
	}
	if !header.Decode(&meta) {
		// A non-list tags field must not hide an otherwise valid skill.
		var labels struct{ Name, Title, Description, Type string }
		if !header.Decode(&labels) {
			return documentLabels{}
		}
		meta = documentLabels{Name: labels.Name, Title: labels.Title, Description: labels.Description, Type: labels.Type}
	}
	meta.Type = strings.TrimSpace(meta.Type)
	meta.Name = strings.TrimSpace(meta.Name)
	meta.Title = strings.TrimSpace(meta.Title)
	meta.Description = strings.Join(strings.Fields(meta.Description), " ")
	tags := meta.Tags[:0]
	for _, raw := range meta.Tags {
		if tag := strings.TrimSpace(raw); tag != "" {
			tags = append(tags, tag)
		}
	}
	meta.Tags = tags
	return meta
}

// Only the recognized labels survive in the file and trash search caches.
func documentHeader(data []byte) string {
	meta := readDocumentLabels(string(data[:min(len(data), documentFrontmatterLimit)]))
	if meta.Type == "" && meta.Name == "" && meta.Title == "" && meta.Description == "" && len(meta.Tags) == 0 {
		return ""
	}
	header, err := yaml.Marshal(meta)
	if err != nil {
		return ""
	}
	return "---\n" + string(header) + "---\n"
}

func documentMetadata(body string) (string, string, string, []string) {
	meta := readDocumentLabels(body)
	if meta.Title == "" {
		meta.Title = meta.Name
	}
	if meta.Tags == nil {
		meta.Tags = []string{}
	}
	return meta.Type, meta.Title, meta.Description, meta.Tags
}

func searchHeader(kind, name, header string) string {
	if header == "" || kind != "skill" && !strings.EqualFold(path.Ext(name), ".md") {
		return ""
	}
	meta := readDocumentLabels(header)
	return strings.Join(append([]string{meta.Type, meta.Name, meta.Title, meta.Description}, meta.Tags...), " ")
}

func (s *ScopedStore) entryView(entry fileEntry) Entry {
	if len(entry.imageMeta) > 0 {
		var image imageInfo
		if json.Unmarshal(entry.imageMeta, &image) == nil {
			if entry.Meta == nil {
				entry.Meta = make(map[string]any)
			}
			entry.Meta["image"] = image
		}
	}
	if entry.libraryKind != "skill" && (!strings.EqualFold(path.Ext(entry.Path), ".md") || entry.Mode.IsDir()) {
		return entry.Entry
	}
	out := documentEntryMeta(entry.Entry, entry.header)
	if entry.libraryKind == "skill" {
		if out.Meta == nil {
			out.Meta = make(map[string]any)
		}
		out.Meta["type"] = "skill"
	}
	return out
}

func documentEntryMeta(result Entry, text string) Entry {
	concept, name, description, tags := documentMetadata(text)
	if concept == "" && name == "" && description == "" && len(tags) == 0 {
		return result
	}
	meta := make(map[string]any, len(result.Meta)+4)
	maps.Copy(meta, result.Meta)
	result.Meta = meta
	if concept != "" {
		result.Meta["type"] = concept
	}
	if name != "" {
		result.Meta["title"] = name
	}
	if description != "" {
		result.Meta["description"] = description
	}
	if len(tags) != 0 {
		result.Meta["tags"] = tags
	}
	return result
}
