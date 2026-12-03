package entstore

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/indexdocument"
	"clara/internal/db/ent/predicate"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	MaxIndexPageSize = 50
	MaxIndexRank     = 5
)

type IndexPage struct {
	Files    []*ent.File
	NextPath string
	NextRank int
}

func (s *Store) SearchIndex(ctx context.Context, accountID, prefix, after, term string) (IndexPage, error) {
	return s.searchIndex(ctx, accountID, prefix, after, term, MaxIndexPageSize)
}

func (s *Store) ListIndexPage(ctx context.Context, accountID, after string, limit int) (IndexPage, error) {
	if limit < 1 || limit > MaxIndexPageSize {
		return IndexPage{}, fs.ErrInvalid
	}
	return s.searchIndex(ctx, accountID, "/", after, "", limit)
}

func (s *Store) searchIndex(ctx context.Context, accountID, prefix, after, term string, limit int) (IndexPage, error) {
	var page IndexPage
	term, err := normalizeIndexSearch(accountID, prefix, after, term)
	if err != nil {
		return page, err
	}
	if after == "" {
		after = prefix
	}
	err = s.Read(ctx, func(tx *ent.Tx) error {
		query := tx.File.Query().Where(indexPathRange(accountID, prefix, after))
		if term != "" {
			query.Where(file.Or(
				func(selector *entsql.Selector) {
					pattern := "%" + escapeSearchPattern.Replace(term) + "%"
					selector.Where(indexPathMatches(selector.C(file.FieldSearchPath), pattern, false))
				},
				file.HasBlobWith(blob.HasIndexDocumentsWith(indexdocument.Or(
					indexdocument.SearchNameContains(term),
					indexdocument.SearchDescriptionContains(term),
					indexdocument.SearchTagsContains(term),
					indexdocument.SearchBodyContains(term),
				))),
			))
		}
		query.Order(ent.Asc(file.FieldPath)).Limit(limit + 1)
		files, err := indexFiles(query, term != "").All(ctx)
		if err != nil {
			return err
		}
		page.Files = files
		if len(page.Files) > limit {
			page.Files = page.Files[:limit]
			page.NextPath = string(page.Files[limit-1].Path)
		}
		return nil
	})
	return page, err
}

func (s *Store) SearchRankedIndex(ctx context.Context, accountID, prefix, after, term string, afterRank int) (IndexPage, error) {
	var page IndexPage
	term, err := normalizeIndexSearch(accountID, prefix, after, term)
	if err != nil {
		return page, err
	}
	if term == "" {
		return page, errors.New("missing ranked index search term")
	}
	if after == prefix || (after == "" && afterRank != 0) || (after != "" && (afterRank < 1 || afterRank > MaxIndexRank)) {
		return page, errors.New("invalid ranked index cursor")
	}

	const rank = "match_rank"
	err = s.Read(ctx, func(tx *ent.Tx) error {
		var hits []struct {
			ID        int64
			Path      []byte
			MatchRank int `sql:"match_rank"`
		}
		query := tx.File.Query().Select(file.FieldID).Modify(func(selector *entsql.Selector) {
			dialect := entsql.Dialect(selector.Dialect())
			node := dialect.Table(file.Table)
			document := dialect.Table(indexdocument.Table)
			scored := dialect.Select(node.C(file.FieldID), node.C(file.FieldPath)).From(node).
				LeftJoin(document).On(node.C(file.FieldDigest), document.C(indexdocument.FieldDigest)).
				AppendSelectExprAs(indexMatchRank(node, document, term), rank)
			indexPathRange(accountID, prefix, prefix)(scored)
			scored.As("ranked")

			selector.From(scored).
				Select(scored.C(file.FieldID), scored.C(file.FieldPath), scored.C(rank)).
				Where(entsql.GT(scored.C(rank), 0)).
				OrderBy(entsql.Desc(scored.C(rank)), scored.C(file.FieldPath)).Limit(MaxIndexPageSize + 1)
			if after != "" {
				selector.Where(entsql.Or(
					entsql.LT(scored.C(rank), afterRank),
					entsql.And(entsql.EQ(scored.C(rank), afterRank), entsql.GT(scored.C(file.FieldPath), []byte(after))),
				))
			}
		})
		if err := query.Scan(ctx, &hits); err != nil {
			return err
		}
		if len(hits) == 0 {
			return nil
		}
		if len(hits) > MaxIndexPageSize {
			hits = hits[:MaxIndexPageSize]
			last := hits[len(hits)-1]
			page.NextPath, page.NextRank = string(last.Path), last.MatchRank
		}

		ids := make([]int64, len(hits))
		positions := make(map[int64]int, len(hits))
		for position, hit := range hits {
			ids[position] = hit.ID
			positions[hit.ID] = position
		}
		files, err := indexFiles(tx.File.Query().Where(file.IDIn(ids...)), true).All(ctx)
		if err != nil {
			return err
		}
		page.Files = make([]*ent.File, len(hits))
		for _, file := range files {
			page.Files[positions[file.ID]] = file
		}
		return nil
	})
	return page, err
}

func indexFiles(query *ent.FileQuery, withBody bool) *ent.FileQuery {
	query.Select(file.FieldPath, file.FieldModifiedAt, file.FieldDigest)
	return query.WithBlob(func(query *ent.BlobQuery) {
		query.Select(blob.FieldSize)
		query.WithIndexDocuments(func(documents *ent.IndexDocumentQuery) {
			fields := []string{indexdocument.FieldName, indexdocument.FieldDescription, indexdocument.FieldTags}
			if withBody {
				fields = append(fields, indexdocument.FieldBody, indexdocument.FieldSearchBody)
			}
			documents.Select(fields...)
		})
	})
}

func normalizeIndexSearch(accountID, prefix, after, term string) (string, error) {
	if accountID == "" || prefix != "/" || (after != "" && !IsIndexDocumentPath(after)) {
		return "", fs.ErrInvalid
	}
	term = strings.TrimSpace(term)
	if len(term) > 512 || !utf8.ValidString(term) || strings.IndexFunc(term, unicode.IsControl) >= 0 {
		return "", fs.ErrInvalid
	}
	return strings.ToLower(term), nil
}

func indexPathRange(accountID, prefix, after string) predicate.File {
	upper := strings.TrimSuffix(prefix, "/") + "0"
	return file.And(
		file.AccountIDEQ(accountID),
		file.KindEQ("index"),
		IndexDocumentFile,
		file.PathGT([]byte(after)),
		file.PathLT([]byte(upper)),
	)
}

// IsIndexDocumentPath accepts a canonical path to a Markdown document at the index root.
func IsIndexDocumentPath(name string) bool {
	filename, absolute := strings.CutPrefix(name, "/")
	return absolute && len(filename) > len(".md") && len(name) <= 4096 && utf8.ValidString(filename) &&
		!strings.ContainsAny(filename, "/\\") && strings.IndexFunc(filename, unicode.IsControl) < 0 &&
		strings.EqualFold(filename[len(filename)-len(".md"):], ".md")
}

// IndexDocumentFile filters nodes to regular Markdown documents at the index root.
func IndexDocumentFile(selector *entsql.Selector) {
	name := selector.C(file.FieldSearchPath)
	mode := selector.C(file.FieldMode)
	selector.Where(entsql.And(
		entsql.NotNull(selector.C(file.FieldDigest)),
		indexTextMatches(name, "/_%.md"),
		indexPathMatches(name, "%/%", true),
		entsql.P(func(builder *entsql.Builder) {
			builder.WriteByte('(').Ident(mode).WriteString(" & ").Arg(int64(fs.ModeType)).WriteString(") = 0")
		}),
	))
}

func indexMatchRank(node, document *entsql.SelectTable, term string) entsql.Querier {
	pattern := "%" + escapeSearchPattern.Replace(term) + "%"
	name := document.C(indexdocument.FieldSearchName)
	return entsql.ExprFunc(func(builder *entsql.Builder) {
		builder.WriteString("CASE WHEN ").Join(entsql.EQ(name, term)).WriteString(" THEN ").Arg(MaxIndexRank).
			WriteString(" WHEN ").Join(indexTextMatches(name, pattern)).WriteString(" THEN 4").
			WriteString(" WHEN ").Join(indexPathMatches(node.C(file.FieldSearchPath), pattern, false)).WriteString(" THEN 3").
			WriteString(" WHEN ").Join(entsql.Or(
			indexTextMatches(document.C(indexdocument.FieldSearchTags), pattern),
			indexTextMatches(document.C(indexdocument.FieldSearchDescription), pattern),
		)).WriteString(" THEN 2").
			WriteString(" WHEN ").Join(indexTextMatches(document.C(indexdocument.FieldSearchBody), pattern)).
			WriteString(" THEN 1 ELSE 0 END")
	})
}

var escapeSearchPattern = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func indexPathMatches(column, pattern string, negate bool) *entsql.Predicate {
	return entsql.P(func(builder *entsql.Builder) {
		builder.WriteString("substr(").Ident(column).WriteString(", 2)")
		if negate {
			builder.WriteString(" NOT")
		}
		builder.WriteString(" LIKE ").Arg(pattern).WriteString(" ESCAPE '!'")
	})
}

func indexTextMatches(column, pattern string) *entsql.Predicate {
	return entsql.P(func(builder *entsql.Builder) {
		builder.Ident(column).WriteString(" LIKE ").Arg(pattern).WriteString(" ESCAPE '!'")
	})
}
