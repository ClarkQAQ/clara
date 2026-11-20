package knowledge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"clara-cloud/internal/blob"

	"gopkg.in/yaml.v3"
)

const (
	spaceDocumentName = "space.md"
	pageDocumentName  = "page.md"
	spaceDocumentType = "Knowledge Space"
	pageDocumentType  = "Knowledge Page"
	maxOKFHeaderBytes = 32 << 10
)

type okfDocument struct {
	head yaml.Node
	body string
}

type okfLabels struct {
	Title, Description string
	Tags               []string
}

func newOKF(kind, title, description string, tags []string, body string) okfDocument {
	doc := okfDocument{head: yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, body: body}
	doc.set("type", kind)
	doc.setLabels(title, description, tags)
	return doc
}

func parseOKF(raw []byte, kind string) (okfDocument, error) {
	var doc okfDocument
	first, rest, ok := bytes.Cut(bytes.TrimPrefix(raw, []byte("\uFEFF")), []byte{'\n'})
	if !ok || !bytes.Equal(bytes.TrimSuffix(first, []byte{'\r'}), []byte("---")) {
		return doc, fs.ErrInvalid
	}
	var offset int
	for line := range bytes.SplitSeq(rest, []byte{'\n'}) {
		if offset > maxOKFHeaderBytes {
			break
		}
		switch strings.TrimSuffix(string(line), "\r") {
		case "---", "...":
			var node yaml.Node
			if err := yaml.Unmarshal(rest[:offset], &node); err != nil || len(node.Content) != 1 {
				return doc, fs.ErrInvalid
			}
			doc.head = *node.Content[0]
			if doc.head.Kind != yaml.MappingNode || doc.head.Decode(new(map[string]any)) != nil {
				return okfDocument{}, fs.ErrInvalid
			}
			var fields struct{ Type string }
			if err := doc.head.Decode(&fields); err != nil || strings.TrimSpace(fields.Type) == "" || fields.Type != kind {
				return okfDocument{}, fs.ErrInvalid
			}
			doc.body = string(rest[min(len(rest), offset+len(line)+1):])
			if err := cleanBody(doc.body, MaxMarkdownBytes); err != nil {
				return okfDocument{}, err
			}
			return doc, nil
		}
		offset += len(line) + 1
	}
	return doc, fs.ErrInvalid
}

func (doc *okfDocument) labels(fallbackTitle string) (okfLabels, error) {
	var labels okfLabels
	if err := doc.head.Decode(&labels); err != nil {
		return labels, fs.ErrInvalid
	}
	if strings.TrimSpace(labels.Title) == "" {
		labels.Title = fallbackTitle
	}
	var labelErr, tagErr error
	labels.Title, labels.Description, labelErr = cleanLabels(labels.Title, labels.Description)
	labels.Tags, tagErr = cleanTags(labels.Tags)
	return labels, errors.Join(labelErr, tagErr)
}

func syncDocumentMeta(writer *blob.KnowledgeWriter, name string, doc *okfDocument) error {
	var values map[string]any
	if err := doc.head.Decode(&values); err != nil {
		return fs.ErrInvalid
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return fs.ErrInvalid
	}
	var meta map[string]any
	if err := json.Unmarshal(encoded, &meta); err != nil {
		return err
	}
	for _, target := range []string{name, path.Dir(name)} {
		entry, err := writer.Stat(target)
		if err != nil {
			return err
		}
		if reflect.DeepEqual(entry.Meta, meta) {
			continue
		}
		patch := make(map[string]any, len(meta)+len(entry.Meta))
		for key := range entry.Meta {
			patch[key] = nil
		}
		for key, value := range meta {
			patch[key] = exactMetaPatch(entry.Meta[key], value)
		}
		if _, err := writer.PatchMeta(target, patch, entry.MetaRevision); err != nil {
			return err
		}
	}
	return nil
}

func exactMetaPatch(previous, next any) any {
	wanted, ok := next.(map[string]any)
	if !ok {
		return next
	}
	current, _ := previous.(map[string]any)
	patch := make(map[string]any, len(wanted)+len(current))
	for key := range current {
		patch[key] = nil
	}
	for key, value := range wanted {
		patch[key] = exactMetaPatch(current[key], value)
	}
	return patch
}

func (doc *okfDocument) set(key string, value any) {
	var node yaml.Node
	_ = node.Encode(value)
	doc.setNode(key, node)
}

func (doc *okfDocument) setNode(key string, node yaml.Node) {
	for i := 0; i < len(doc.head.Content); i += 2 {
		if doc.head.Content[i].Value == key {
			doc.head.Content[i+1] = &node
			return
		}
	}
	doc.head.Content = append(doc.head.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &node)
}

func (doc *okfDocument) remove(key string) {
	for i := 0; i < len(doc.head.Content); i += 2 {
		if doc.head.Content[i].Value == key {
			doc.head.Content = slices.Delete(doc.head.Content, i, i+2)
			return
		}
	}
}

func (doc *okfDocument) patch(patch map[string]any) {
	for _, key := range slices.Sorted(maps.Keys(patch)) {
		value := patch[key]
		if value == nil {
			doc.remove(key)
			continue
		}
		changes, ok := value.(map[string]any)
		if !ok {
			doc.set(key, value)
			continue
		}
		var nested okfDocument
		nested.head = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for i := 0; i < len(doc.head.Content); i += 2 {
			if doc.head.Content[i].Value == key {
				if previous := doc.head.Content[i+1]; previous.Kind == yaml.MappingNode {
					nested.head = *previous
				}
				break
			}
		}
		nested.patch(changes)
		doc.setNode(key, nested.head)
	}
}

func (doc *okfDocument) setLabels(title, description string, tags []string) {
	doc.set("title", title)
	doc.set("description", description)
	if tags != nil {
		doc.set("tags", tags)
	}
}

func (doc *okfDocument) bytes() ([]byte, error) {
	header, err := doc.headerBytes()
	if err != nil {
		return nil, err
	}
	return []byte("---\n" + string(header) + "---\n" + doc.body), nil
}

func (doc *okfDocument) headerBytes() ([]byte, error) {
	header, err := yaml.Marshal(&doc.head)
	if err != nil || len(header) > maxOKFHeaderBytes {
		return nil, fs.ErrInvalid
	}
	return header, nil
}
