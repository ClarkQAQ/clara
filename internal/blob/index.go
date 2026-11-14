package blob

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

const (
	indexMaxFileBytes = 1 << 20
	indexPageSize     = 50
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

func putIndexDocument(ctx context.Context, tx *sql.Tx, digest string, body []byte) error {
	name, description, tags := indexMetadata(string(body))
	encoded, err := json.Marshal(tags)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO index_documents(digest,name,description,tags,body) VALUES(?,?,?,?,?)
	ON CONFLICT(digest) DO NOTHING`, digest, name, description, string(encoded), string(body))
	return err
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

func (s *ScopedStore) validateIndexDestination(ctx context.Context, tx *sql.Tx, account, from, to string) error {
	entry, err := s.stat(ctx, tx, account, from)
	if err != nil {
		return err
	}
	if !entry.Mode.IsDir() {
		return validateIndexFilename(to)
	}
	if len(to) > len(from) {
		var size int
		err = tx.QueryRowContext(ctx, `SELECT max(length(CAST(path AS BLOB))) FROM special_files
		WHERE account_id=? AND kind='index' AND `+subtree,
			append([]any{account}, treeArgs(from)...)...).Scan(&size)
		if err == nil && size+len(to)-len(from) > 4096 {
			return fs.ErrInvalid
		}
	}
	return err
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
	after, err := decodeIndexCursor(cursor, key, prefix)
	if err != nil {
		return page, err
	}
	const fields = `f.path,f.mode,coalesce(b.size,0),f.modified_at,coalesce(f.digest,''),
	coalesce(d.name,''),coalesce(d.description,''),coalesce(d.tags,'[]')`
	const from = ` FROM special_files f LEFT JOIN index_documents d ON f.digest=d.digest
	LEFT JOIN blobs b ON f.digest=b.digest
	WHERE f.account_id=?1 AND f.kind='index' AND f.path>?2 AND f.path<?3`
	const order = ` ORDER BY f.path LIMIT ?5`
	upper := prefix[:len(prefix)-1] + "0"
	pathOffset := utf8.RuneCountInString(prefix) + 1
	var rows *sql.Rows
	if term == "" {
		rows, err = s.db.QueryContext(ctx, `SELECT `+fields+`,''`+from+
			` AND instr(substr(f.path,?4),'/')=0`+order, account, after, upper, pathOffset, indexPageSize+1)
	} else {
		// The trigram tokenizer indexes substrings of three characters or more.
		// One- and two-character queries use a literal substring within the account scope.
		pattern := `d.id IN (SELECT rowid FROM index_documents_fts WHERE index_documents_fts MATCH ?7)`
		word := `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
		if utf8.RuneCountInString(term) < 3 {
			pattern = `instr(lower(d.body),lower(?7))>0 OR instr(lower(d.name),lower(?7))>0
			OR instr(lower(d.description),lower(?7))>0 OR instr(lower(d.tags),lower(?7))>0`
			word = term
		}
		rows, err = s.db.QueryContext(ctx, `SELECT `+fields+`,
		CASE WHEN instr(lower(d.body),lower(?6))>0
		THEN substr(d.body,max(1,instr(lower(d.body),lower(?6))-40),length(?6)+100)
		ELSE '' END`+from+` AND f.digest IS NOT NULL
		AND (instr(lower(substr(f.path,?4)),lower(?6))>0 OR `+pattern+`)`+order,
			account, after, upper, pathOffset, indexPageSize+1, term, word)
	}
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Files) == indexPageSize {
			page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(key + page.Files[len(page.Files)-1].Path))
			break
		}
		var item IndexDocument
		var mode fs.FileMode
		var tags string
		if err := rows.Scan(&item.Path, &mode, &item.Size, &item.ModifiedAt, &item.Revision,
			&item.Name, &item.Description, &tags, &item.Snippet); err != nil {
			return IndexPage{}, err
		}
		item.Directory = mode.IsDir()
		if item.Name == "" {
			item.Name = path.Base(item.Path)
			if !item.Directory {
				item.Name = strings.TrimSuffix(item.Name, path.Ext(item.Name))
			}
		}
		if err := json.Unmarshal([]byte(tags), &item.Tags); err != nil {
			return IndexPage{}, err
		}
		item.Snippet = strings.Join(strings.Fields(item.Snippet), " ")
		page.Files = append(page.Files, item)
	}
	return page, rows.Err()
}

func indexCursorKey(account, prefix, term string) string {
	hash := fnv.New64a()
	_, _ = fmt.Fprintf(hash, "%q:%q:%q", account, prefix, term)
	return fmt.Sprintf("%016x:", hash.Sum64())
}

func decodeIndexCursor(cursor, key, prefix string) (string, error) {
	if cursor == "" {
		return prefix, nil
	}
	if len(cursor) > base64.RawURLEncoding.EncodedLen(4096+len(key)) {
		return "", fs.ErrInvalid
	}
	details, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", fs.ErrInvalid
	}
	name, ok := strings.CutPrefix(string(details), key)
	if !ok || !strings.HasPrefix(name, prefix) || name == prefix || !validIndexPath(name) {
		return "", fs.ErrInvalid
	}
	clean, err := Clean(name)
	if err != nil || clean != name {
		return "", fs.ErrInvalid
	}
	return name, nil
}
