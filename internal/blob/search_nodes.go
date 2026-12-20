package blob

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/storageterm"
	"clara/internal/db/entstore"
	"clara/internal/searchtext"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
)

type SearchRoot struct {
	Account string
	Scope   Scope
	Path    string
	Virtual string
	Name    string
	Kind    string `json:",omitempty"`
}

type SearchHit struct {
	Entry
	EntryKind string
	Name      string
	Snippet   string
}

type SearchPage struct {
	Hits       []SearchHit
	NextCursor string
}

func contentHeader(source contentSource, alreadyRead []byte) (string, error) {
	if source.stage != nil {
		return source.header, nil
	}
	if alreadyRead != nil {
		return documentHeader(alreadyRead), nil
	}
	reader, err := source.open()
	if err != nil {
		return "", err
	}
	prefix, err := io.ReadAll(io.LimitReader(reader, documentFrontmatterLimit))
	return documentHeader(prefix), errors.Join(err, reader.Close())
}

type headerPrefix struct{ bytes.Buffer }

func (p *headerPrefix) Write(data []byte) (int, error) {
	_, err := p.Buffer.Write(data[:min(len(data), documentFrontmatterLimit-p.Len())])
	return len(data), err
}

func (s *ScopedStore) updateNodeIndex(ctx context.Context, tx *ent.Tx, item *ent.File, reindex bool) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	previousName := item.LibraryName
	if err := s.syncLibraryNode(ctx, tx.Client(), item); err != nil {
		return err
	}
	if s.kind == ConversationFiles {
		return nil
	}
	if s.kind == Index && (item.Digest == nil || !fs.FileMode(item.Mode).IsRegular() || !entstore.IsIndexDocumentPath(string(item.Path))) {
		return nil
	}
	if s.kind == SkillPacks && packSkillManifest(string(item.Path)) {
		if err := s.syncSkillHeader(ctx, tx, item.AccountID, string(item.Path), item.SearchText, item.ModifiedAt); err != nil {
			return err
		}
	}
	if !reindex && previousName == item.LibraryName {
		return nil
	}
	return s.indexNodeTerms(ctx, tx, item)
}

func (s *ScopedStore) syncSkillHeader(ctx context.Context, tx *ent.Tx, account, manifest, header string, modified int64) error {
	skill, err := s.nodes(tx.Client(), account).Where(filePath(path.Dir(manifest))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	change := tx.File.UpdateOneID(skill.ID).SetModifiedAt(modified)
	if skill.SearchText == header {
		return change.Exec(ctx)
	}
	skill, err = change.SetSearchText(header).Save(ctx)
	if err != nil {
		return err
	}
	return s.indexNodeTerms(ctx, tx, skill)
}

func (s *ScopedStore) indexNodeTerms(ctx context.Context, tx *ent.Tx, item *ent.File) error {
	if _, err := tx.StorageTerm.Delete().Where(storageterm.NodeIDEQ(item.ID)).Exec(ctx); err != nil {
		return err
	}
	terms := make(map[string]int)
	for _, field := range []struct {
		text   string
		weight int
	}{{item.LibraryName, 9}, {item.SearchPath, 8}, {string(item.Meta), 5}, {searchHeader(item.LibraryKind, item.SearchPath, item.SearchText), 5}} {
		searchtext.Visit(searchtext.Normalize(field.text), searchtext.CJKAll, func(term string) {
			terms[term] = max(terms[term], field.weight)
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

func stickerLiteralMatch(query string) predicate.File {
	return file.Or(file.LibraryNameContains(query), file.SearchPathContains(query), func(sel *sql.Selector) {
		sel.Where(sql.P(func(b *sql.Builder) {
			column := sel.C(file.FieldMeta)
			if b.Dialect() == dialect.Postgres {
				b.WriteString("EXISTS (SELECT 1 FROM jsonb_path_query(CAST(").Ident(column).
					WriteString(" AS jsonb), '$.** ? (@.type() == \"string\")') AS metadata(value) WHERE strpos(metadata.value #>> '{}', ").Arg(query).WriteString(") > 0)")
				return
			}
			b.WriteString("EXISTS (SELECT 1 FROM json_tree(").Ident(column).
				WriteString(") WHERE type = 'text' AND instr(atom, ").Arg(query).WriteString(") > 0)")
		}))
	})
}

func storageSearchTerms(query string) []string {
	seen := make(map[string]bool)
	var terms []string
	searchtext.Visit(query, searchtext.CJKIsolated, func(term string) {
		if !seen[term] {
			seen[term] = true
			terms = append(terms, term)
		}
	})
	return terms
}

// Large queries use one parameter to stay within the database's bind-variable capacity.
func matchStorageTerms(column string, terms []string) *sql.Predicate {
	if len(terms) <= fileBatchSize {
		values := make([]any, len(terms))
		for i, term := range terms {
			values[i] = term
		}
		return sql.In(column, values...)
	}
	data, _ := json.Marshal(terms)
	return sql.P(func(b *sql.Builder) {
		b.Ident(column)
		if b.Dialect() == dialect.Postgres {
			b.WriteString(" IN (SELECT jsonb_array_elements_text(CAST(").Arg(string(data)).WriteString(" AS jsonb)))")
		} else {
			b.WriteString(" IN (SELECT value FROM json_each(").Arg(string(data)).WriteString("))")
		}
	})
}

func (s *Store) SearchNodes(ctx context.Context, actor string, roots []SearchRoot, query, cursor string, limit int) (SearchPage, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	var page SearchPage
	literal := strings.TrimSpace(query)
	literalSearch := literal != "" && !strings.ContainsRune(literal, 0) && !strings.ContainsFunc(literal, func(char rune) bool {
		return unicode.IsLetter(char) || unicode.IsNumber(char)
	}) && !slices.ContainsFunc(roots, func(root SearchRoot) bool {
		return root.Scope != StickerPacks || root.Kind != "sticker" && root.Kind != "sticker_pack"
	})
	if !literalSearch {
		query = searchtext.Normalize(query)
	} else {
		query = literal
	}
	if len(query) > s.Limits().SearchBytes || len(cursor) > 256 || limit < 1 || limit > 100 {
		return page, fs.ErrInvalid
	}
	var terms []string
	if !literalSearch {
		terms = storageSearchTerms(query)
	}
	if len(roots) == 0 || len(terms) == 0 && !literalSearch {
		return page, nil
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
		type rankedHit struct {
			ID    int64
			Score int
		}
		var hits []rankedHit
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
			if root.Kind != "" {
				filters[i] = file.And(filters[i], file.LibraryKindEQ(root.Kind))
			}
			if root.Scope == Space && root.Account != actor {
				filters[i] = file.And(filters[i], func(selector *sql.Selector) {
					selector.Where(shareableFilePathCondition(selector.C(file.FieldPath)))
				})
			}
		}
		// Each root batch shares the cursor. Merge in global rank order before paging.
		const rootBatchSize = 128
		for batch := range slices.Chunk(filters, rootBatchSize) {
			var part []rankedHit
			if literalSearch {
				query := tx.File.Query().Where(file.LibraryHiddenEQ(false), file.Or(batch...), file.IDGT(position.ID), stickerLiteralMatch(literal))
				if err := query.Order(ent.Asc(file.FieldID)).Limit(limit+1).Select(file.FieldID).Modify(func(sel *sql.Selector) {
					sel.AppendSelectExprAs(sql.Expr("1"), "score")
				}).Scan(ctx, &part); err != nil {
					return err
				}
			} else if err := tx.StorageTerm.Query().Select(storageterm.FieldNodeID).Modify(func(sel *sql.Selector) {
				dialect := sql.Dialect(sel.Dialect())
				nodes := dialect.Table(file.Table)
				scope := dialect.Select(nodes.C(file.FieldID)).From(nodes)
				file.Or(batch...)(scope)
				scope.Where(sql.EQ(nodes.C(file.FieldLibraryHidden), false))
				idColumn := sel.C(storageterm.FieldNodeID)
				scoreColumn := sql.Sum(sel.C(storageterm.FieldWeight))
				sel.Select(sql.As(idColumn, "id"), sql.As(scoreColumn, "score"))
				sel.Where(sql.In(idColumn, scope)).Where(matchStorageTerms(sel.C(storageterm.FieldTerm), terms)).GroupBy(idColumn)
				match := sql.EQ(sql.Count(idColumn), len(terms))
				if position.ID != 0 {
					match = sql.And(match, sql.Or(sql.LT(scoreColumn, position.Score), sql.And(sql.EQ(scoreColumn, position.Score), sql.GT(idColumn, position.ID))))
				}
				sel.Having(match).OrderBy(sql.Desc("score"), sql.Asc(idColumn)).Limit(limit + 1)
			}).Scan(ctx, &part); err != nil {
				return err
			}
			hits = append(hits, part...)
		}
		if len(filters) > rootBatchSize {
			slices.SortFunc(hits, func(a, b rankedHit) int {
				return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.ID, b.ID))
			})
			hits = slices.Compact(hits)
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
			kind, name := node.LibraryKind, node.LibraryName
			if kind == "skill" {
				entry = documentEntryMeta(entry, node.SearchText)
			}
			if Scope(node.Kind) == Memory {
				kind, name = "", path.Base(entry.Path)
			}
			for _, root := range permitted {
				if node.AccountID == root.Account && Scope(node.Kind) == root.Scope && underPath(entry.Path, root.Path) {
					entry.Path = viewPath(root.Virtual, root.Path, entry.Path)
					break
				}
			}
			page.Hits = append(page.Hits, SearchHit{
				Entry: entry, EntryKind: kind, Name: name,
			})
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
