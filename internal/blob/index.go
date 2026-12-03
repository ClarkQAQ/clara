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
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

const (
	indexMaxFileBytes = 1 << 20
	indexPageSize     = entstore.MaxIndexPageSize
	indexRankedCursor = "v2:"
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
	name, description, tags := indexMetadata(string(body))
	encoded, err := json.Marshal(tags)
	if err != nil {
		return err
	}
	return tx.IndexDocument.Create().SetDigest(digest).SetName(name).SetDescription(description).
		SetTags(string(encoded)).SetBody(string(body)).
		OnConflictColumns(indexdocument.FieldDigest).Ignore().Exec(ctx)
}

func ReadFrontmatter(body string, limit int, target any) bool {
	header := strings.TrimPrefix(body[:min(len(body), limit)], "\uFEFF")
	first, rest, hasLines := strings.Cut(header, "\n")
	delimiter := strings.TrimSpace(first)
	if !hasLines || delimiter != "---" && delimiter != "+++" {
		return false
	}
	offset := 0
	for line := range strings.SplitSeq(rest, "\n") {
		closing := strings.TrimSpace(line)
		if closing == delimiter || delimiter == "---" && closing == "..." {
			decode := yaml.Unmarshal
			if delimiter == "+++" {
				decode = toml.Unmarshal
			}
			return decode([]byte(rest[:offset]), target) == nil
		}
		offset += len(line) + 1
	}
	return false
}

func indexMetadata(body string) (string, string, []string) {
	_, title, description, tags := documentMetadata(body)
	return title, description, tags
}

func documentMetadata(body string) (string, string, string, []string) {
	var meta struct {
		Type        string   `yaml:"type" toml:"type"`
		Name        string   `yaml:"name" toml:"name"`
		Title       string   `yaml:"title" toml:"title"`
		Description string   `yaml:"description" toml:"description"`
		Tags        []string `yaml:"tags" toml:"tags"`
	}
	if !ReadFrontmatter(body, 32<<10, &meta) {
		return "", "", "", []string{}
	}
	name := strings.TrimSpace(meta.Title)
	if name == "" {
		name = strings.TrimSpace(meta.Name)
	}
	tags := make([]string, 0, min(len(meta.Tags), 20))
	for _, raw := range meta.Tags {
		if len(tags) == 20 {
			break
		}
		if tag := indexLabel(raw, 80); tag != "" {
			tags = append(tags, tag)
		}
	}
	return indexLabel(meta.Type, 120), indexLabel(name, 200), indexLabel(meta.Description, 600), tags
}

func searchHeader(scope Scope, name, body string) string {
	if scope != Index && !(scope == Skills && path.Base(name) == "skill.md") && !strings.HasSuffix(name, ".md") {
		return ""
	}
	concept, title, description, tags := documentMetadata(body)
	return strings.Join(append([]string{concept, title, description}, tags...), " ")
}

func (s *ScopedStore) entryView(entry fileEntry) Entry {
	result := entry.Entry
	if !strings.EqualFold(path.Ext(entry.Path), ".md") || entry.Mode.IsDir() {
		return result
	}
	concept, name, description, tags := documentMetadata(entry.text)
	if concept == "" && name == "" && description == "" && len(tags) == 0 {
		return result
	}
	result.Meta = make(map[string]any, len(entry.Meta)+4)
	maps.Copy(result.Meta, entry.Meta)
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

// SearchIndex searches titles, metadata, filenames, and Markdown at the index root.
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
				item.Snippet = indexSnippet(document.Body, document.SearchBody, term)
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

func indexSnippet(body, searchable, term string) string {
	if term == "" {
		return ""
	}
	offset := strings.Index(searchable, strings.ToLower(term))
	if offset < 0 {
		return ""
	}
	start := max(0, utf8.RuneCountInString(searchable[:offset])-40)
	end := start + utf8.RuneCountInString(term) + 100
	runes := []rune(body)
	return strings.Join(strings.Fields(string(runes[start:min(end, len(runes))])), " ")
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
