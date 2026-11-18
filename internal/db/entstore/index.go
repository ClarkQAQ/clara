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
	"clara-cloud/ent/specialfile"
	entsql "entgo.io/ent/dialect/sql"
)

const indexPageSize = 50

type IndexPage struct {
	Files    []*ent.SpecialFile
	NextPath string
}

func (s *Store) SearchIndex(ctx context.Context, accountID, prefix, after, term string) (IndexPage, error) {
	var page IndexPage
	if accountID == "" || !strings.HasPrefix(prefix, "/") || !strings.HasSuffix(prefix, "/") ||
		!utf8.ValidString(prefix) || (after != "" && (!utf8.ValidString(after) || !strings.HasPrefix(after, prefix))) {
		return page, errors.New("invalid index page scope")
	}
	term = strings.TrimSpace(term)
	if len(term) > 512 || !utf8.ValidString(term) || strings.IndexFunc(term, unicode.IsControl) >= 0 {
		return page, errors.New("invalid index search term")
	}
	term = strings.ToLower(term)
	if after == "" {
		after = prefix
	}
	upper := strings.TrimSuffix(prefix, "/") + "0"
	offset := utf8.RuneCountInString(prefix) + 1
	err := s.Read(ctx, func(tx *ent.Tx) error {
		query := tx.SpecialFile.Query().Where(
			specialfile.AccountIDEQ(accountID),
			specialfile.KindEQ("index"),
			specialfile.PathGT([]byte(after)),
			specialfile.PathLT([]byte(upper)),
		)
		if term == "" {
			query.Where(func(selector *entsql.Selector) {
				selector.Where(relativePathMatches(selector, offset, "%/%", true))
			})
		} else {
			query.Where(specialfile.DigestNotNil(), specialfile.Or(
				func(selector *entsql.Selector) {
					pattern := "%" + escapeSearchPattern.Replace(term) + "%"
					selector.Where(relativePathMatches(selector, offset, pattern, false))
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

var escapeSearchPattern = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func relativePathMatches(selector *entsql.Selector, offset int, pattern string, negate bool) *entsql.Predicate {
	return entsql.P(func(builder *entsql.Builder) {
		builder.WriteString("substr(").Ident(selector.C(specialfile.FieldSearchPath)).WriteString(", ").Arg(offset).WriteString(")")
		if negate {
			builder.WriteString(" NOT")
		}
		builder.WriteString(" LIKE ").Arg(pattern).WriteString(" ESCAPE '!'")
	})
}
