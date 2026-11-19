package knowledge

import (
	"context"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara-cloud/ent"
	"clara-cloud/ent/account"
	"clara-cloud/ent/wikimember"
	"clara-cloud/ent/wikipage"
	"clara-cloud/ent/wikisearchdocument"
	"clara-cloud/ent/wikisearchterm"
	"clara-cloud/ent/wikispace"
	"clara-cloud/internal/db/entstore"
	entsql "entgo.io/ent/dialect/sql"
	"golang.org/x/text/unicode/norm"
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

func normalizeSearchText(value string) string {
	return strings.Join(strings.Fields(strings.ToLower(norm.NFKC.String(value))), " ")
}

func isHanCharacter(value rune) bool {
	return unicode.In(value, unicode.Han, unicode.Hiragana, unicode.Katakana)
}

func visitSearchTerms(value string, singleHan bool, emit func(string)) {
	word := make([]rune, 0, 32)
	var last rune
	flush := func() {
		if len(word) > 0 {
			emit(string(word))
			word = word[:0]
		}
	}
	for _, value := range normalizeSearchText(value) {
		switch {
		case isHanCharacter(value):
			flush()
			if last != 0 {
				emit(string([]rune{last, value}))
			}
			if singleHan {
				emit(string(value))
			}
			last = value
		case unicode.IsLetter(value) || unicode.IsDigit(value) || unicode.IsMark(value):
			last = 0
			if len(word) == 29 {
				flush()
			}
			word = append(word, value)
		default:
			flush()
			last = 0
		}
	}
	flush()
}

func wikiPageTerms(page *Page) map[string]int {
	terms := make(map[string]int)
	add := func(text string, singleHan bool, weight int) {
		visitSearchTerms(text, singleHan, func(term string) {
			terms[term] = max(terms[term], weight)
		})
	}
	add(page.Markdown, false, 1)
	add(page.Description, true, 4)
	for _, tag := range page.Tags {
		add(tag, true, 4)
	}
	add(page.Title, true, 16)
	return terms
}

// The index and its projection are derived from the committed page revision.
func (s *Service) indexPage(ctx context.Context, tx *ent.Tx, page *Page) error {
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
	return tx.WikiSearchDocument.Create().SetPageID(page.ID).SetTitleKey(normalizeSearchText(page.Title)).SetBody(page.Markdown).
		OnConflictColumns(wikisearchdocument.FieldPageID).UpdateNewValues().Exec(ctx)
}

func searchWords(query string) []string {
	var result []string
	visitSearchTerms(query, false, func(term string) {
		if !slices.Contains(result, term) {
			result = append(result, term)
		}
	})
	if len(result) == 0 && utf8.RuneCountInString(query) == 1 {
		value, _ := utf8.DecodeRuneInString(query)
		if isHanCharacter(value) {
			result = append(result, query)
		}
	}
	return result
}

func wikiSearchScope(table *entsql.SelectTable, scope []Reference) *entsql.Predicate {
	clauses := make([]*entsql.Predicate, 0, len(scope))
	for _, item := range scope {
		p := entsql.EQ(table.C(wikisearchterm.FieldSpaceID), item.SpaceID)
		if item.PageID != "" {
			p = entsql.And(p, entsql.EQ(table.C(wikisearchterm.FieldPageID), item.PageID))
		}
		clauses = append(clauses, p)
	}
	return entsql.Or(clauses...)
}

func (s *Service) Search(ctx context.Context, actor string, scope []Reference, query, cursor string, limit int) (SearchResult, error) {
	var result SearchResult
	if actor == "" || len(query) > 512 || !utf8.ValidString(query) || len(scope) > 50 || limit < 0 || limit > 50 {
		return result, fs.ErrInvalid
	}
	query = normalizeSearchText(query)
	words := searchWords(query)
	if len(words) > 16 {
		return result, fs.ErrInvalid
	}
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
			access := dialect.Table(wikimember.Table)
			documents := dialect.Table(wikisearchdocument.Table)
			pageID := postings.C(wikisearchterm.FieldPageID)
			spaceID := postings.C(wikisearchterm.FieldSpaceID)
			scored := dialect.Select(pageID).From(postings).
				Join(pages).On(pageID, pages.C(wikipage.FieldID)).
				Join(spaces).On(spaceID, spaces.C(wikispace.FieldID)).
				Join(documents).On(pageID, documents.C(wikisearchdocument.FieldPageID)).
				LeftJoin(access).OnP(entsql.And(
					entsql.ColumnsEQ(spaceID, access.C(wikimember.FieldSpaceID)),
					entsql.EQ(access.C(wikimember.FieldAccountID), actor),
					entsql.GT(access.C(wikimember.FieldJoinedAt), 0),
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
					entsql.In(postings.C(wikisearchterm.FieldTerm), stringsToAny(words)...),
					entsql.EQ(pages.C(wikipage.FieldDeletedAt), 0),
					entsql.EQ(spaces.C(wikispace.FieldDeletedAt), 0),
					entsql.Or(entsql.EQ(spaces.C(wikispace.FieldOwnerID), actor), entsql.NotNull(access.C(wikimember.FieldID))),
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
		pages, err := tx.WikiPage.Query().Where(wikipage.IDIn(ids...)).
			Select(wikipage.FieldID, wikipage.FieldSpaceID, wikipage.FieldParentID, wikipage.FieldTitle, wikipage.FieldDescription,
				wikipage.FieldTags, wikipage.FieldRevision, wikipage.FieldCreatedAt, wikipage.FieldUpdatedAt).All(ctx)
		if err != nil {
			return err
		}
		documents, err := tx.WikiSearchDocument.Query().Where(wikisearchdocument.PageIDIn(ids...)).
			Select(wikisearchdocument.FieldPageID, wikisearchdocument.FieldBody).All(ctx)
		if err != nil {
			return err
		}
		byID := make(map[string]*ent.WikiPage, len(pages))
		bodyByID := make(map[string]string, len(documents))
		for _, page := range pages {
			byID[page.ID] = page
		}
		for _, document := range documents {
			bodyByID[document.PageID] = document.Body
		}
		result.Hits = make([]SearchHit, 0, len(hits))
		for _, hit := range hits {
			page := toPageSummary(byID[hit.PageID])
			body := bodyByID[hit.PageID]
			if body == "" {
				body = page.Description
			}
			result.Hits = append(result.Hits, SearchHit{Page: page, Snippet: wikiSnippet(body, query, words), SpaceName: hit.SpaceName})
		}
		return nil
	})
	return result, err
}

func stringsToAny(values []string) []any {
	result := make([]any, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}
	return result
}

func wikiSnippet(body, query string, words []string) string {
	const width = 180
	body = strings.Join(strings.Fields(body), " ")
	lower := strings.ToLower(body)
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
	text := []rune(body)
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
