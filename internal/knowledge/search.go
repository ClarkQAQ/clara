package knowledge

import (
	"context"
	"encoding/json"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikisearchdocument"
	"clara/internal/db/ent/wikisearchterm"
	"clara/internal/db/ent/wikispace"
	"clara/internal/db/entstore"
	"clara/internal/searchtext"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

type Reference struct {
	SpaceID string
	PageID  string
}

type SearchHit struct {
	Page      Page
	Snippet   string
	SpaceName string
}

type SearchResult struct {
	Hits       []SearchHit
	NextCursor string
}

func wikiPageTerms(page *ent.WikiPage) map[string]int {
	terms := make(map[string]int)
	add := func(text string, weight int) {
		searchtext.Visit(searchtext.Normalize(text), searchtext.CJKAll, func(term string) {
			terms[term] = max(terms[term], weight)
		})
	}
	add(page.Description, 4)
	for _, tag := range page.Tags {
		add(tag, 4)
	}
	add(page.Title, 16)
	return terms
}

func (s *Service) refreshPage(ctx context.Context, tx *ent.Tx, previous, page *ent.WikiPage) error {
	if err := s.Blobs.RefreshKnowledgeNode(ctx, tx, pageDocumentPath(page.SpaceID, page.ID)); err != nil {
		return err
	}
	if previous != nil && previous.Title == page.Title && previous.Description == page.Description && slices.Equal(previous.Tags, page.Tags) {
		return nil
	}
	return indexPage(ctx, tx, page)
}

func indexPage(ctx context.Context, tx *ent.Tx, page *ent.WikiPage) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	terms := wikiPageTerms(page)
	previous, err := tx.WikiSearchTerm.Query().Where(wikisearchterm.PageIDEQ(page.ID)).
		Select(wikisearchterm.FieldTerm, wikisearchterm.FieldWeight).All(ctx)
	if err != nil {
		return err
	}
	var remove []string
	for _, old := range previous {
		if terms[old.Term] == old.Weight {
			delete(terms, old.Term)
		} else if terms[old.Term] == 0 {
			remove = append(remove, old.Term)
		}
	}
	for batch := range slices.Chunk(remove, 200) {
		if _, err := tx.WikiSearchTerm.Delete().Where(wikisearchterm.PageIDEQ(page.ID), wikisearchterm.TermIn(batch...)).Exec(ctx); err != nil {
			return err
		}
	}
	changes := make([]*ent.WikiSearchTermCreate, 0, len(terms))
	for term, weight := range terms {
		changes = append(changes, tx.WikiSearchTerm.Create().SetPageID(page.ID).SetSpaceID(page.SpaceID).SetTerm(term).SetWeight(weight))
	}
	for batch := range slices.Chunk(changes, 120) {
		if err := tx.WikiSearchTerm.CreateBulk(batch...).OnConflictColumns(wikisearchterm.FieldPageID, wikisearchterm.FieldTerm).
			UpdateNewValues().Exec(ctx); err != nil {
			return err
		}
	}
	return tx.WikiSearchDocument.Create().SetPageID(page.ID).SetTitleKey(searchtext.Normalize(page.Title)).
		OnConflictColumns(wikisearchdocument.FieldPageID).UpdateNewValues().Exec(ctx)
}

func searchWords(query string) []string {
	var result []string
	seen := make(map[string]bool)
	searchtext.Visit(query, searchtext.CJKIsolated, func(term string) {
		if !seen[term] {
			seen[term] = true
			result = append(result, term)
		}
	})
	return result
}

// Bind each set as a single array. IN preserves one posting per term even
// when a page appears in several scopes and avoids SQL parameter limits.
func wikiSearchSet(column string, values []string) *entsql.Predicate {
	raw, _ := json.Marshal(values)
	return entsql.P(func(b *entsql.Builder) {
		b.Ident(column)
		if b.Dialect() == dialect.Postgres {
			b.WriteString(" IN (SELECT jsonb_array_elements_text(CAST(").Arg(string(raw)).WriteString(" AS jsonb)))")
		} else {
			b.WriteString(" IN (SELECT value FROM json_each(").Arg(string(raw)).WriteString("))")
		}
	})
}

func wikiSearchScope(table *entsql.SelectTable, scope []Reference) *entsql.Predicate {
	var spaces []string
	var pages [][2]string
	for _, item := range scope {
		if item.PageID == "" {
			spaces = append(spaces, item.SpaceID)
		} else {
			pages = append(pages, [2]string{item.SpaceID, item.PageID})
		}
	}
	spaceID := table.C(wikisearchterm.FieldSpaceID)
	if len(pages) == 0 {
		return wikiSearchSet(spaceID, spaces)
	}
	raw, _ := json.Marshal(pages)
	p := entsql.P(func(b *entsql.Builder) {
		b.WriteString("(").Ident(spaceID).WriteString(", ").Ident(table.C(wikisearchterm.FieldPageID)).WriteString(")")
		if b.Dialect() == dialect.Postgres {
			b.WriteString(" IN (SELECT value->>0, value->>1 FROM jsonb_array_elements(CAST(").Arg(string(raw)).WriteString(" AS jsonb)))")
		} else {
			b.WriteString(" IN (SELECT json_extract(value,'$[0]'),json_extract(value,'$[1]') FROM json_each(").Arg(string(raw)).WriteString("))")
		}
	})
	if len(spaces) == 0 {
		return p
	}
	return entsql.Or(wikiSearchSet(spaceID, spaces), p)
}

func (s *Service) Search(ctx context.Context, actor string, scope []Reference, query, cursor string, limit int) (SearchResult, error) {
	var result SearchResult
	if actor == "" || len(query) > s.Blobs.Limits().SearchBytes || !utf8.ValidString(query) || limit < 0 || limit > 50 {
		return result, fs.ErrInvalid
	}
	query = searchtext.Normalize(query)
	words := searchWords(query)
	if len(words) == 0 {
		if cursor != "" {
			return result, fs.ErrInvalid
		}
		return result, nil
	}
	if limit == 0 {
		limit = 20
	}
	keys := make([]string, 0, len(scope)+3)
	for _, ref := range scope {
		if ref.SpaceID == "" || len(ref.SpaceID) > 100 || len(ref.PageID) > 100 {
			return result, fs.ErrInvalid
		}
		keys = append(keys, ref.SpaceID+"/"+ref.PageID)
	}
	slices.Sort(keys)
	key := cursorKey(append([]string{"wiki-search", actor, query}, keys...)...)
	after, err := decodeCursor(key, cursor)
	if err != nil {
		return result, err
	}
	var afterRank int
	var afterID string
	if after != "" {
		rawRank, id, ok := strings.Cut(after, ":")
		afterRank, err = strconv.Atoi(rawRank)
		if err != nil || !ok || afterRank <= 0 || id == "" {
			return result, fs.ErrInvalid
		}
		afterID = id
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		enabled, err := tx.Account.Query().Where(account.IDEQ(actor), account.DisabledEQ(false)).Exist(ctx)
		if err != nil || !enabled {
			return err
		}

		type candidate struct {
			PageID    string `sql:"page_id"`
			SpaceName string `sql:"space_name"`
			Rank      int    `sql:"match_rank"`
		}
		var hits []candidate
		const nameColumn = "space_name"
		const rankColumn = "match_rank"
		err = tx.WikiSearchTerm.Query().Select(wikisearchterm.FieldID).Modify(func(q *entsql.Selector) {
			dialect := entsql.Dialect(q.Dialect())
			postings := dialect.Table(wikisearchterm.Table)
			pages := dialect.Table(wikipage.Table)
			spaces := dialect.Table(wikispace.Table)
			access := dialect.Table(storagegrant.Table)
			documents := dialect.Table(wikisearchdocument.Table)
			pageID := postings.C(wikisearchterm.FieldPageID)
			spaceID := postings.C(wikisearchterm.FieldSpaceID)
			scored := dialect.Select(pageID).From(postings).
				Join(pages).On(pageID, pages.C(wikipage.FieldID)).
				Join(spaces).On(spaceID, spaces.C(wikispace.FieldID)).
				Join(documents).On(pageID, documents.C(wikisearchdocument.FieldPageID)).
				LeftJoin(access).OnP(entsql.And(
				entsql.ColumnsEQ(spaces.C(wikispace.FieldStorageNodeID), access.C(storagegrant.FieldNodeID)),
				entsql.ColumnsEQ(spaces.C(wikispace.FieldOwnerID), access.C(storagegrant.FieldOwnerID)),
				entsql.EQ(access.C(storagegrant.FieldAccountID), actor),
				entsql.GT(access.C(storagegrant.FieldJoinedAt), 0),
			))
			spaceName := spaces.C(wikispace.FieldName)
			title := documents.C(wikisearchdocument.FieldTitleKey)
			rank := entsql.ExprFunc(func(b *entsql.Builder) {
				b.WriteString("SUM(").WriteString(postings.C(wikisearchterm.FieldWeight)).
					WriteString(") + CASE WHEN ").WriteString(title).WriteString(" = ").Arg(query).
					WriteString(" THEN 1000 ELSE 0 END")
			})
			scored.AppendSelectAs(spaceName, nameColumn).
				AppendSelectExprAs(rank, rankColumn).
				Where(entsql.And(
					wikiSearchSet(postings.C(wikisearchterm.FieldTerm), words),
					entsql.EQ(pages.C(wikipage.FieldDeletedAt), 0),
					entsql.EQ(spaces.C(wikispace.FieldDeletedAt), 0),
					entsql.Or(entsql.EQ(spaces.C(wikispace.FieldOwnerID), actor), entsql.NotNull(access.C(storagegrant.FieldID))),
				)).
				GroupBy(pageID, spaceName, title).
				Having(entsql.P(func(b *entsql.Builder) { b.WriteString("COUNT(*) = ").Arg(len(words)) })).
				As("matching_wiki_pages")
			if len(scope) > 0 {
				scored.Where(wikiSearchScope(postings, scope))
			}
			q.From(scored).Select(scored.C(wikisearchterm.FieldPageID), scored.C(nameColumn), scored.C(rankColumn)).
				OrderBy(entsql.Desc(scored.C(rankColumn)), scored.C(wikisearchterm.FieldPageID)).Limit(limit + 1)
			if afterID != "" {
				q.Where(entsql.Or(
					entsql.LT(scored.C(rankColumn), afterRank),
					entsql.And(entsql.EQ(scored.C(rankColumn), afterRank), entsql.GT(scored.C(wikisearchterm.FieldPageID), afterID)),
				))
			}
		}).Scan(ctx, &hits)
		if err != nil || len(hits) == 0 {
			return err
		}
		if len(hits) > limit {
			hits = hits[:limit]
			last := hits[len(hits)-1]
			result.NextCursor = encodeCursor(key, strconv.Itoa(last.Rank)+":"+last.PageID)
		}
		ids := make([]string, 0, len(hits))
		for _, hit := range hits {
			ids = append(ids, hit.PageID)
		}
		pages, err := tx.WikiPage.Query().Where(wikipage.IDIn(ids...)).Select(pageSummaryFields...).All(ctx)
		if err != nil {
			return err
		}
		byID := make(map[string]*ent.WikiPage, len(pages))
		for _, page := range pages {
			byID[page.ID] = page
		}
		result.Hits = make([]SearchHit, 0, len(hits))
		for _, hit := range hits {
			page := toPageSummary(byID[hit.PageID])
			result.Hits = append(result.Hits, SearchHit{Page: page, Snippet: wikiSnippet(page.Description, query, words), SpaceName: hit.SpaceName})
		}
		return nil
	})
	return result, err
}

func wikiSnippet(description, query string, words []string) string {
	const width = 180
	description = strings.Join(strings.Fields(description), " ")
	lower := strings.ToLower(description)
	position := strings.Index(lower, query)
	if position < 0 {
		for _, word := range words {
			if position = strings.Index(lower, word); position >= 0 {
				break
			}
		}
	}
	location := 0
	if position >= 0 {
		location = utf8.RuneCountInString(lower[:position])
	}
	text := []rune(description)
	start := min(max(0, location-width/4), len(text))
	end := min(start+width, len(text))
	snippet := string(text[start:end])
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(text) {
		snippet += "…"
	}
	return snippet
}
