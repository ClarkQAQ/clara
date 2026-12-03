package blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/storageterm"
	"clara/internal/db/entstore"
	"clara/internal/searchtext"
	"entgo.io/ent/dialect/sql"
)

const searchTextLimit = 256 << 10

type SearchRoot struct {
	Account string
	Scope   Scope
	Path    string
	Virtual string
	Name    string
}

type SearchHit struct {
	Entry
	Snippet string
}

type SearchPage struct {
	Hits       []SearchHit
	NextCursor string
}

func contentSearchText(source contentSource, alreadyRead []byte) (string, error) {
	if source.stage != nil {
		return source.searchText, nil
	}
	if alreadyRead != nil {
		return searchableBytes(alreadyRead), nil
	}
	reader, err := source.open()
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(io.LimitReader(reader, searchTextLimit+1))
	return searchableBytes(body), errors.Join(err, reader.Close())
}

type searchPrefix struct{ bytes.Buffer }

func (p *searchPrefix) Write(data []byte) (int, error) {
	length := len(data)
	_, err := p.Buffer.Write(data[:min(length, searchTextLimit+1-p.Len())])
	return length, err
}

func searchableBytes(body []byte) string {
	if len(body) > searchTextLimit {
		cut := searchTextLimit
		for cut > 0 && !utf8.RuneStart(body[cut]) {
			cut--
		}
		body = body[:cut]
	}
	if !utf8.Valid(body) || strings.IndexByte(string(body), 0) >= 0 {
		return ""
	}
	return string(body)
}

func (s *ScopedStore) updateNodeIndex(ctx context.Context, tx *ent.Tx, item *ent.File) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	if s.kind == sharedSkillSnapshot || s.kind == ConversationFiles {
		return nil
	}
	if s.kind == Index && (item.Digest == nil || !fs.FileMode(item.Mode).IsRegular() || !entstore.IsIndexDocumentPath(string(item.Path))) {
		return nil
	}
	if _, err := tx.StorageTerm.Delete().Where(storageterm.NodeIDEQ(item.ID)).Exec(ctx); err != nil {
		return err
	}
	terms := make(map[string]int)
	for _, field := range []struct {
		text   string
		weight int
	}{{item.SearchPath, 8}, {string(item.Meta), 5}, {searchHeader(s.kind, item.SearchPath, item.SearchText), 5}, {item.SearchText, 1}} {
		searchtext.Visit(searchtext.Normalize(field.text), searchtext.CJKAll, func(term string) {
			if len(term) <= 128 && (len(terms) < 4096 || terms[term] != 0) {
				terms[term] = max(terms[term], field.weight)
			}
		})
	}
	builders := make([]*ent.StorageTermCreate, 0, len(terms))
	for term, weight := range terms {
		builders = append(builders, tx.StorageTerm.Create().SetNodeID(item.ID).SetTerm(term).SetWeight(weight))
	}
	for batch := range slices.Chunk(builders, fileBatchSize) {
		if err := tx.StorageTerm.CreateBulk(batch...).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

type nodeSearchCursor struct {
	Key   string `json:"k"`
	Score int    `json:"s"`
	ID    int64  `json:"i"`
}

func (s *Store) SearchNodes(ctx context.Context, actor string, roots []SearchRoot, query, cursor string, limit int) (SearchPage, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	var page SearchPage
	query = searchtext.Normalize(query)
	if len(query) > 512 || len(roots) > 1024 || len(cursor) > 256 || limit < 1 || limit > 100 {
		return page, fs.ErrInvalid
	}
	var terms []string
	searchtext.Visit(query, searchtext.CJKIsolated, func(term string) {
		if len(term) <= 128 && !slices.Contains(terms, term) {
			terms = append(terms, term)
		}
	})
	if len(terms) == 0 || len(roots) == 0 {
		return page, nil
	}
	if len(terms) > 32 {
		return page, fs.ErrInvalid
	}
	for _, root := range roots {
		if root.Scope == Index && root.Path != "/" && !entstore.IsIndexDocumentPath(root.Path) {
			return page, fs.ErrInvalid
		}
	}
	scope, err := json.Marshal(roots)
	if err != nil {
		return page, err
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(actor+"\x00"+query+"\x00"+string(scope))))
	position := nodeSearchCursor{Key: key}
	if cursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(data, &position) != nil || position.Key != key || position.ID <= 0 || position.Score <= 0 {
			return page, fs.ErrInvalid
		}
	}
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		permitted, err := s.permittedSearchRoots(ctx, tx.Client(), actor, roots)
		if err != nil || len(permitted) == 0 {
			return err
		}
		var hits []struct {
			ID    int64
			Score int
		}
		filters := make([]predicate.File, len(permitted))
		for i, root := range permitted {
			filters[i] = file.And(file.AccountIDEQ(root.Account), file.KindEQ(string(root.Scope)))
			if root.Scope == ProjectInstructions {
				filters[i] = file.And(filters[i], filePath(root.Path))
			} else if root.Path != "/" {
				filters[i] = file.And(filters[i], pathTree(root.Path))
			}
			if root.Scope == Index {
				filters[i] = file.And(filters[i], entstore.IndexDocumentFile)
			}
			if root.Scope == Space && root.Account != actor {
				filters[i] = file.And(filters[i], func(selector *sql.Selector) {
					selector.Where(shareableFilePathCondition(selector.C(file.FieldPath)))
				})
			}
		}
		if err := tx.StorageTerm.Query().Select(storageterm.FieldNodeID).Modify(func(sel *sql.Selector) {
			dialect := sql.Dialect(sel.Dialect())
			nodes := dialect.Table(file.Table)
			scope := dialect.Select(nodes.C(file.FieldID)).From(nodes)
			file.Or(filters...)(scope)
			idColumn := sel.C(storageterm.FieldNodeID)
			scoreColumn := sql.Sum(sel.C(storageterm.FieldWeight))
			values := make([]any, 0, len(terms))
			for _, term := range terms {
				values = append(values, term)
			}
			sel.Select(sql.As(idColumn, "id"), sql.As(scoreColumn, "score"))
			sel.Where(sql.In(idColumn, scope)).Where(sql.In(sel.C(storageterm.FieldTerm), values...)).GroupBy(idColumn)
			match := sql.EQ(sql.Count(idColumn), len(terms))
			if position.ID != 0 {
				match = sql.And(match, sql.Or(sql.LT(scoreColumn, position.Score), sql.And(sql.EQ(scoreColumn, position.Score), sql.GT(idColumn, position.ID))))
			}
			sel.Having(match).OrderBy(sql.Desc("score"), sql.Asc(idColumn)).Limit(limit + 1)
		}).Scan(ctx, &hits); err != nil {
			return err
		}
		if len(hits) > limit {
			hits = hits[:limit]
			last := hits[limit-1]
			data, err := json.Marshal(nodeSearchCursor{Key: key, Score: last.Score, ID: last.ID})
			if err != nil {
				return err
			}
			page.NextCursor = base64.RawURLEncoding.EncodeToString(data)
		}
		ids := make([]int64, 0, len(hits))
		for _, hit := range hits {
			ids = append(ids, hit.ID)
		}
		nodes, err := tx.File.Query().Where(file.IDIn(ids...)).WithBlob().All(ctx)
		if err != nil {
			return err
		}
		byID := make(map[int64]*ent.File, len(nodes))
		for _, node := range nodes {
			byID[node.ID] = node
		}
		for _, hit := range hits {
			node := byID[hit.ID]
			entry := s.Scope(Scope(node.Kind)).entryView(nodeEntry(node))
			for _, root := range permitted {
				if node.AccountID == root.Account && Scope(node.Kind) == root.Scope && underPath(entry.Path, root.Path) {
					entry.Path = viewPath(root.Virtual, root.Path, entry.Path)
					break
				}
			}
			page.Hits = append(page.Hits, SearchHit{Entry: entry, Snippet: searchExcerpt(node.SearchText, query, terms)})
		}
		return nil
	})
	return page, err
}

func underPath(name, root string) bool {
	return name == root || strings.HasPrefix(name, strings.TrimSuffix(root, "/")+"/")
}

func viewPath(virtual, root, name string) string {
	return path.Join(virtual, strings.TrimPrefix(name, strings.TrimSuffix(root, "/")))
}

func searchExcerpt(body, query string, terms []string) string {
	if body == "" {
		return ""
	}
	text := strings.ToLower(body)
	first := strings.Index(text, query)
	if first < 0 {
		for _, term := range terms {
			if first = strings.Index(text, term); first >= 0 {
				break
			}
		}
	}
	first = max(0, first)
	start := max(0, utf8.RuneCountInString(text[:first])-40)
	runes := []rune(body)
	start = min(start, len(runes))
	return string(runes[start:min(len(runes), start+150)])
}

func (s *Store) BackfillSearch(ctx context.Context) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	for {
		rows, err := s.db.File.Query().Where(file.SearchIndexedEQ(false),
			file.Or(file.KindNEQ(string(Index)), entstore.IndexDocumentFile)).WithBlob().Order(ent.Asc(file.FieldID)).Limit(50).All(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		// Load content before opening the metadata transaction. The digest is
		// rechecked inside the transaction before the result can be published.
		texts := make(map[int64]string, len(rows))
		for _, node := range rows {
			if node.Digest == nil || Scope(node.Kind) == sharedSkillSnapshot || Scope(node.Kind) == LegacyInstructions {
				continue
			}
			reader, err := s.backend.open(ctx, *node.Digest)
			if err != nil {
				return fmt.Errorf("backfill file %d: %w", node.ID, err)
			}
			data, err := io.ReadAll(io.LimitReader(reader, searchTextLimit+1))
			if err := errors.Join(err, reader.Close()); err != nil {
				return err
			}
			texts[node.ID] = searchableBytes(data)
		}
		byAccount := make(map[string][]*ent.File)
		for _, node := range rows {
			byAccount[node.AccountID] = append(byAccount[node.AccountID], node)
		}
		for _, account := range slices.Sorted(maps.Keys(byAccount)) {
			if err := s.backfillOwnerSearch(ctx, account, byAccount[account], texts); err != nil {
				return err
			}
		}
	}
}

func (s *Store) backfillOwnerSearch(ctx context.Context, account string, nodes []*ent.File, texts map[int64]string) error {
	return s.writeAccount(ctx, account, false, func(tx *ent.Tx) error {
		for _, node := range nodes {
			current, err := tx.File.Get(ctx, node.ID)
			if ent.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			if current.SearchIndexed || digestValue(current.Digest) != digestValue(node.Digest) {
				continue
			}
			current, err = current.Update().SetPath(current.Path).SetSearchText(texts[node.ID]).SetSearchIndexed(true).Save(ctx)
			if err != nil {
				return err
			}
			if err := s.Scope(Scope(node.Kind)).updateNodeIndex(ctx, tx, current); err != nil {
				return err
			}
		}
		return nil
	})
}

func digestValue(digest *string) string {
	if digest == nil {
		return ""
	}
	return *digest
}
