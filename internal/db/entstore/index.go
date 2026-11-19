package entstore

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara-cloud/ent"
	"clara-cloud/ent/blob"
	"clara-cloud/ent/indexdocument"
	"clara-cloud/ent/predicate"
	"clara-cloud/ent/specialfile"
	entsql "entgo.io/ent/dialect/sql"
)

const indexPageSize = 50

// MaxIndexRank is the highest relevance tier for a matching document.
const MaxIndexRank = 5

type IndexPage struct {
	Files    []*ent.SpecialFile
	NextPath string
	NextRank int
}

func (s *Store) SearchIndex(ctx context.Context, accountID, prefix, after, term string) (IndexPage, error) {
	var page IndexPage
	term, err := normalizeIndexSearch(accountID, prefix, after, term)
	if err != nil {
		return page, err
	}
	if after == "" {
		after = prefix
	}
	offset := utf8.RuneCountInString(prefix) + 1
	err = s.Read(ctx, func(tx *ent.Tx) error {
		query := tx.SpecialFile.Query().Where(indexPathRange(accountID, prefix, after))
		if term == "" {
			query.Where(func(selector *entsql.Selector) {
				selector.Where(indexPathMatches(selector.C(specialfile.FieldSearchPath), offset, "%/%", true))
			})
		} else {
			query.Where(specialfile.DigestNotNil(), specialfile.Or(
				func(selector *entsql.Selector) {
					pattern := "%" + escapeSearchPattern.Replace(term) + "%"
					selector.Where(indexPathMatches(selector.C(specialfile.FieldSearchPath), offset, pattern, false))
				},
				specialfile.HasBlobWith(blob.HasIndexDocumentsWith(indexdocument.Or(
					indexdocument.SearchNameContains(term),
					indexdocument.SearchDescriptionContains(term),
					indexdocument.SearchTagsContains(term),
					indexdocument.SearchBodyContains(term),
				))),
			))
		}
		files, err := query.Order(ent.Asc(specialfile.FieldPath)).Limit(indexPageSize + 1).
			WithBlob(func(query *ent.BlobQuery) { query.WithIndexDocuments() }).All(ctx)
		if err != nil {
			return err
		}
		page.Files = files
		if len(page.Files) > indexPageSize {
			page.Files = page.Files[:indexPageSize]
			page.NextPath = string(page.Files[indexPageSize-1].Path)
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
	offset := utf8.RuneCountInString(prefix) + 1
	err = s.Read(ctx, func(tx *ent.Tx) error {
		var hits []struct {
			ID        int64
			Path      []byte
			MatchRank int `sql:"match_rank"`
		}
		query := tx.SpecialFile.Query().Select(specialfile.FieldID).Modify(func(selector *entsql.Selector) {
			dialect := entsql.Dialect(selector.Dialect())
			file := dialect.Table(specialfile.Table)
			document := dialect.Table(indexdocument.Table)
			scored := dialect.Select(file.C(specialfile.FieldID), file.C(specialfile.FieldPath)).From(file).
				LeftJoin(document).On(file.C(specialfile.FieldDigest), document.C(indexdocument.FieldDigest)).
				AppendSelectExprAs(indexMatchRank(file, document, offset, term), rank)
			indexPathRange(accountID, prefix, prefix)(scored)
			specialfile.DigestNotNil()(scored)
			scored.As("ranked")

			selector.From(scored).
				Select(scored.C(specialfile.FieldID), scored.C(specialfile.FieldPath), scored.C(rank)).
				Where(entsql.GT(scored.C(rank), 0)).
				OrderBy(entsql.Desc(scored.C(rank)), scored.C(specialfile.FieldPath)).Limit(indexPageSize + 1)
			if after != "" {
				selector.Where(entsql.Or(
					entsql.LT(scored.C(rank), afterRank),
					entsql.And(entsql.EQ(scored.C(rank), afterRank), entsql.GT(scored.C(specialfile.FieldPath), []byte(after))),
				))
			}
		})
		if err := query.Scan(ctx, &hits); err != nil {
			return err
		}
		if len(hits) == 0 {
			return nil
		}
		if len(hits) > indexPageSize {
			hits = hits[:indexPageSize]
			last := hits[len(hits)-1]
			page.NextPath, page.NextRank = string(last.Path), last.MatchRank
		}

		ids := make([]int64, len(hits))
		positions := make(map[int64]int, len(hits))
		for position, hit := range hits {
			ids[position] = hit.ID
			positions[hit.ID] = position
		}
		files, err := tx.SpecialFile.Query().Where(specialfile.IDIn(ids...)).
			WithBlob(func(query *ent.BlobQuery) { query.WithIndexDocuments() }).All(ctx)
		if err != nil {
			return err
		}
		page.Files = make([]*ent.SpecialFile, len(hits))
		for _, file := range files {
			page.Files[positions[file.ID]] = file
		}
		return nil
	})
	return page, err
}

func normalizeIndexSearch(accountID, prefix, after, term string) (string, error) {
	if accountID == "" || !strings.HasPrefix(prefix, "/") || !strings.HasSuffix(prefix, "/") ||
		!utf8.ValidString(prefix) || (after != "" && (!utf8.ValidString(after) || !strings.HasPrefix(after, prefix))) {
		return "", errors.New("invalid index page scope")
	}
	term = strings.TrimSpace(term)
	if len(term) > 512 || !utf8.ValidString(term) || strings.IndexFunc(term, unicode.IsControl) >= 0 {
		return "", errors.New("invalid index search term")
	}
	return strings.ToLower(term), nil
}

func indexPathRange(accountID, prefix, after string) predicate.SpecialFile {
	upper := strings.TrimSuffix(prefix, "/") + "0"
	return specialfile.And(
		specialfile.AccountIDEQ(accountID),
		specialfile.KindEQ("index"),
		specialfile.PathGT([]byte(after)),
		specialfile.PathLT([]byte(upper)),
	)
}

func indexMatchRank(file, document *entsql.SelectTable, offset int, term string) entsql.Querier {
	pattern := "%" + escapeSearchPattern.Replace(term) + "%"
	name := document.C(indexdocument.FieldSearchName)
	return entsql.ExprFunc(func(builder *entsql.Builder) {
		builder.WriteString("CASE WHEN ").Join(entsql.EQ(name, term)).WriteString(" THEN ").Arg(MaxIndexRank).
			WriteString(" WHEN ").Join(indexTextMatches(name, pattern)).WriteString(" THEN 4").
			WriteString(" WHEN ").Join(indexPathMatches(file.C(specialfile.FieldSearchPath), offset, pattern, false)).WriteString(" THEN 3").
			WriteString(" WHEN ").Join(entsql.Or(
			indexTextMatches(document.C(indexdocument.FieldSearchTags), pattern),
			indexTextMatches(document.C(indexdocument.FieldSearchDescription), pattern),
		)).WriteString(" THEN 2").
			WriteString(" WHEN ").Join(indexTextMatches(document.C(indexdocument.FieldSearchBody), pattern)).
			WriteString(" THEN 1 ELSE 0 END")
	})
}

var escapeSearchPattern = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func indexPathMatches(column string, offset int, pattern string, negate bool) *entsql.Predicate {
	return entsql.P(func(builder *entsql.Builder) {
		builder.WriteString("substr(").Ident(column).WriteString(", ").Arg(offset).WriteString(")")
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
