package blob

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"maps"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/indexdocument"
	"clara/internal/db/entstore"
	"gopkg.in/yaml.v3"
)

const (
	indexMaxFileBytes        = 1 << 20
	documentFrontmatterLimit = 32 << 10
	documentTitleLimit       = 200
	documentDescriptionLimit = 600
	documentTagLimit         = 80
	documentTagsLimit        = 20
	indexPageSize            = entstore.MaxIndexPageSize
	indexRankedCursor        = "v2:"
)

type IndexDocument struct {
	Path        string   `json:"path"`
	Size        int64    `json:"size"`
	ModifiedAt  int64    `json:"modifiedAt"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Snippet     string   `json:"snippet"`
	Revision    string   `json:"revision"`
}

type IndexPage struct {
	Files      []IndexDocument `json:"files"`
	NextCursor string          `json:"nextCursor"`
}

func (s *ScopedStore) MaxIndexDocumentBytes() int64 {
	return min(s.MaxFileBytes(), indexMaxFileBytes)
}

func CleanIndexDocumentPath(name string) (string, error) {
	name, err := Clean(name)
	if err != nil {
		return "", err
	}
	if !entstore.IsIndexDocumentPath(name) {
		return "", fs.ErrInvalid
	}
	return name, nil
}

func (s *ScopedStore) validateIndexDocument(body []byte) error {
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return fs.ErrInvalid
	}
	if int64(len(body)) > s.MaxIndexDocumentBytes() {
		return ErrTreeLimit
	}
	return nil
}

func putIndexDocument(ctx context.Context, tx *ent.Tx, digest string, body []byte) error {
	_, name, description, tags := documentMetadata(string(body[:min(len(body), documentFrontmatterLimit)]))
	encoded, err := json.Marshal(tags)
	if err != nil {
		return err
	}
	return tx.IndexDocument.Create().SetDigest(digest).SetName(name).SetDescription(description).
		SetTags(string(encoded)).
		OnConflictColumns(indexdocument.FieldDigest).Ignore().Exec(ctx)
}

type documentLabels struct {
	Type        string   `yaml:"type,omitempty" toml:"type"`
	Name        string   `yaml:"name,omitempty" toml:"name"`
	Title       string   `yaml:"title,omitempty" toml:"title"`
	Description string   `yaml:"description,omitempty" toml:"description"`
	Tags        []string `yaml:"tags,omitempty" toml:"tags"`
}

func readDocumentLabels(body string) documentLabels {
	var meta documentLabels
	header := splitFrontmatter(body, documentFrontmatterLimit)
	if header.header == "" {
		return documentLabels{}
	}
	if !header.decode(&meta) {
		// A non-list tags field must not hide an otherwise valid skill.
		var labels struct{ Name, Title, Description, Type string }
		if !header.decode(&labels) {
			return documentLabels{}
		}
		meta = documentLabels{Name: labels.Name, Title: labels.Title, Description: labels.Description, Type: labels.Type}
	}
	meta.Type = indexLabel(meta.Type, 120)
	meta.Name = indexLabel(meta.Name, documentTitleLimit)
	meta.Title = indexLabel(meta.Title, documentTitleLimit)
	meta.Description = indexLabel(meta.Description, 1024)
	tags := make([]string, 0, min(len(meta.Tags), documentTagsLimit))
	for _, raw := range meta.Tags {
		if len(tags) == documentTagsLimit {
			break
		}
		if tag := indexLabel(raw, documentTagLimit); tag != "" {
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
	return meta.Type, meta.Title, indexLabel(meta.Description, documentDescriptionLimit), meta.Tags
}

func searchHeader(kind, name, header string) string {
	if header == "" || kind != "skill" && !strings.HasSuffix(name, ".md") {
		return ""
	}
	meta := readDocumentLabels(header)
	return strings.Join(append([]string{meta.Type, meta.Name, meta.Title, meta.Description}, meta.Tags...), " ")
}

func (s *ScopedStore) entryView(entry fileEntry) Entry {
	if !strings.EqualFold(path.Ext(entry.Path), ".md") || entry.Mode.IsDir() {
		return entry.Entry
	}
	return documentEntryMeta(entry.Entry, entry.header)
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

func indexLabel(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= limit {
		return text
	}
	for offset := range text {
		if limit == 0 {
			return text[:offset]
		}
		limit--
	}
	return text
}

func (s *ScopedStore) ListIndex(ctx context.Context, account, root, cursor string) (IndexPage, error) {
	return s.SearchIndex(ctx, account, root, "", cursor)
}

func (s *ScopedStore) ListIndexPage(ctx context.Context, account, cursor string, limit int) (IndexPage, error) {
	if limit == 0 {
		limit = indexPageSize
	}
	return s.searchIndex(ctx, account, "", cursor, limit)
}

// SearchIndex searches titles, descriptions, tags, and filenames at the index root.
func (s *ScopedStore) SearchIndex(ctx context.Context, account, root, term, cursor string) (IndexPage, error) {
	root, err := Clean(root)
	if err != nil {
		return IndexPage{}, err
	}
	if root != "/" {
		return IndexPage{}, fs.ErrInvalid
	}
	return s.searchIndex(ctx, account, strings.TrimSpace(term), cursor, indexPageSize)
}

func (s *ScopedStore) searchIndex(ctx context.Context, account, term, cursor string, limit int) (IndexPage, error) {
	page := IndexPage{Files: []IndexDocument{}}
	if s.kind != Index {
		return page, fs.ErrInvalid
	}
	const root = "/"
	key := indexCursorKey(account, root, term)
	after, rank, err := decodeIndexCursor(cursor, key)
	if err != nil {
		return page, err
	}
	if term == "" && rank != 0 {
		return page, fs.ErrInvalid
	}
	var results entstore.IndexPage
	switch {
	case term == "":
		results, err = s.db.ListIndexPage(ctx, account, after, limit)
	case after == "" || rank != 0:
		results, err = s.db.SearchRankedIndex(ctx, account, root, after, term, rank)
	default:
		results, err = s.db.SearchIndex(ctx, account, root, after, term)
	}
	if err != nil {
		return page, err
	}
	for _, file := range results.Files {
		item := IndexDocument{
			Path:       string(file.Path),
			ModifiedAt: file.ModifiedAt, Tags: []string{},
		}
		if object := file.Edges.Blob; object != nil {
			item.Size = object.Size
			item.Revision = object.ID
			if document := object.Edges.IndexDocuments; document != nil {
				item.Name = document.Name
				item.Description = document.Description
				if err := json.Unmarshal([]byte(document.Tags), &item.Tags); err != nil {
					return IndexPage{}, err
				}
			}
		}
		if item.Name == "" {
			item.Name = strings.TrimSuffix(path.Base(item.Path), path.Ext(item.Path))
		}
		page.Files = append(page.Files, item)
	}
	if results.NextPath != "" {
		page.NextCursor = encodeIndexCursor(key, results.NextPath, results.NextRank)
	}
	return page, nil
}

func indexCursorKey(account, prefix, term string) string {
	hash := fnv.New64a()
	_, _ = fmt.Fprintf(hash, "%q:%q:%q", account, prefix, term)
	return fmt.Sprintf("%016x:", hash.Sum64())
}

func encodeIndexCursor(key, name string, rank int) string {
	if rank != 0 {
		name = indexRankedCursor + strconv.Itoa(rank) + ":" + name
	}
	return base64.RawURLEncoding.EncodeToString([]byte(key + name))
}

func decodeIndexCursor(cursor, key string) (string, int, error) {
	if cursor == "" {
		return "", 0, nil
	}
	maxSize := 4096 + len(key) + len(indexRankedCursor) + len(strconv.Itoa(entstore.MaxIndexRank)) + 1
	if len(cursor) > base64.RawURLEncoding.EncodedLen(maxSize) {
		return "", 0, fs.ErrInvalid
	}
	details, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", 0, fs.ErrInvalid
	}
	name, ok := strings.CutPrefix(string(details), key)
	if !ok {
		return "", 0, fs.ErrInvalid
	}
	var rank int
	if ranked, ok := strings.CutPrefix(name, indexRankedCursor); ok {
		rankText, remainder, found := strings.Cut(ranked, ":")
		rank, err = strconv.Atoi(rankText)
		if !found || err != nil || rank < 1 || rank > entstore.MaxIndexRank || rankText != strconv.Itoa(rank) {
			return "", 0, fs.ErrInvalid
		}
		name = remainder
	}
	if !entstore.IsIndexDocumentPath(name) {
		return "", 0, fs.ErrInvalid
	}
	return name, rank, nil
}
