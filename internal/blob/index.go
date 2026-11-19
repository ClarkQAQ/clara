package blob

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara-cloud/ent"
	"clara-cloud/ent/indexdocument"
	"clara-cloud/internal/db/entstore"
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

const (
	indexMaxFileBytes = 1 << 20
	indexPageSize     = 50
	indexRankedCursor = "v2:"
)

type IndexDocument struct {
	Path        string   `json:"path"`
	Directory   bool     `json:"directory"`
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
	return min(s.maxFile, indexMaxFileBytes)
}

func validIndexPath(name string) bool {
	return utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validateIndexFilename(name string) error {
	if !validIndexPath(name) || !strings.EqualFold(path.Ext(name), ".md") || len(path.Base(name)) == len(".md") {
		return fs.ErrInvalid
	}
	return nil
}

func (s *ScopedStore) validateIndexDocument(name string, body []byte) error {
	if err := validateIndexFilename(name); err != nil {
		return err
	}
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

func indexMetadata(body string) (string, string, []string) {
	var meta struct {
		Name        string   `yaml:"name" toml:"name"`
		Title       string   `yaml:"title" toml:"title"`
		Description string   `yaml:"description" toml:"description"`
		Tags        []string `yaml:"tags" toml:"tags"`
	}
	const headerLimit = 32 << 10
	header := strings.TrimPrefix(body[:min(len(body), headerLimit)], "\uFEFF")
	first, rest, hasLines := strings.Cut(header, "\n")
	delimiter := strings.TrimSuffix(first, "\r")
	if hasLines && (delimiter == "---" || delimiter == "+++") {
		offset := 0
		for line := range strings.SplitSeq(rest, "\n") {
			if closing := strings.TrimSuffix(line, "\r"); closing == delimiter || delimiter == "---" && closing == "..." {
				decode := yaml.Unmarshal
				if delimiter == "+++" {
					decode = toml.Unmarshal
				}
				if err := decode([]byte(rest[:offset]), &meta); err != nil {
					return "", "", []string{}
				}
				break
			}
			offset += len(line) + 1
		}
	}
	name := strings.TrimSpace(meta.Name)
	if name == "" {
		name = strings.TrimSpace(meta.Title)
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
	return indexLabel(name, 200), indexLabel(meta.Description, 600), tags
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

// SearchIndex searches titles, metadata, paths and Markdown within a directory tree.
func (s *ScopedStore) SearchIndex(ctx context.Context, account, root, term, cursor string) (IndexPage, error) {
	page := IndexPage{Files: []IndexDocument{}}
	term = strings.TrimSpace(term)
	if s.kind != Index || len(term) > 512 || !validIndexPath(term) {
		return page, fs.ErrInvalid
	}
	info, err := s.Stat(ctx, account, root)
	if err != nil {
		return page, err
	}
	if !info.Mode.IsDir() {
		return page, fs.ErrInvalid
	}
	prefix := strings.TrimSuffix(info.Path, "/") + "/"
	key := indexCursorKey(account, prefix, term)
	after, rank, err := decodeIndexCursor(cursor, key, prefix)
	if err != nil {
		return page, err
	}
	if term == "" && rank != 0 {
		return page, fs.ErrInvalid
	}
	var results entstore.IndexPage
	if term != "" && (after == "" || rank != 0) {
		results, err = s.db.SearchRankedIndex(ctx, account, prefix, after, term, rank)
	} else {
		results, err = s.db.SearchIndex(ctx, account, prefix, after, term)
	}
	if err != nil {
		return page, err
	}
	for _, file := range results.Files {
		item := IndexDocument{
			Path: string(file.Path), Directory: fs.FileMode(file.Mode).IsDir(),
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
			item.Name = path.Base(item.Path)
			if !item.Directory {
				item.Name = strings.TrimSuffix(item.Name, path.Ext(item.Name))
			}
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

func decodeIndexCursor(cursor, key, prefix string) (string, int, error) {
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
	if !strings.HasPrefix(name, prefix) || name == prefix || !validIndexPath(name) {
		return "", 0, fs.ErrInvalid
	}
	clean, err := Clean(name)
	if err != nil || clean != name {
		return "", 0, fs.ErrInvalid
	}
	return name, rank, nil
}
