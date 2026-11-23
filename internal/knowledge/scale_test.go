package knowledge

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"clara-cloud/ent"
	"clara-cloud/internal/testutil/postgresfixture"
)

func TestWikiCatalogScale(t *testing.T) {
	if os.Getenv("CLARA_WIKI_SCALE_TEST") != "1" {
		t.Skip("set CLARA_WIKI_SCALE_TEST=1 to run the 10,000-page acceptance test")
	}
	t.Run("SQLite", func(t *testing.T) { measureWikiCatalog(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { measureWikiCatalog(t, postgresfixture.DSN(t)) })
}

func measureWikiCatalog(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	service := wikiFixture(t, dsn, 0)
	space, err := service.CreateSpace(ctx, "owner", "\u7814\u53d1\u8d44\u6599", "")
	if err != nil {
		t.Fatal(err)
	}
	private, err := service.CreateSpace(ctx, "other", "\u5176\u4ed6\u56e2\u961f", "")
	if err != nil {
		t.Fatal(err)
	}
	const count = 10_020
	// Seed the same index and metadata used by Search and ListPages. Blob content
	// and re-indexing on edits are covered through the write workflow tests.
	notes := strings.Repeat("## \u8fd0\u7ef4\u7ef4\u62a4\n\n\u5148\u6838\u9a8c\u7ebf\u4e0a\u670d\u52a1\u3001\u7248\u672c\u6807\u8bb0\u548c\u6570\u636e\u5e93\u8fde\u63a5\uff0c\u518d\u66f4\u65b0\u76d1\u63a7\u89c4\u5219\u3002 "+
		"Check deployment status, feature flags, audit logs, database pool, request latency and current alerts.\n\n", 75)
	for first := 0; first < count; first += 100 {
		if err := service.DB.Write(ctx, func(tx *ent.Tx) error {
			for i := first; i < min(first+100, count); i++ {
				parent := space.ID
				if i >= 10_000 {
					parent = private.ID
				}
				page := Page{ID: fmt.Sprintf("scale_page_%05d", i), SpaceID: parent,
					Title: fmt.Sprintf("\u8fd0\u884c\u624b\u518c %05d", i), Description: "\u5e94\u7528\u7ef4\u62a4", Markdown: notes,
					Tags: []string{"\u8fd0\u7ef4", "\u751f\u4ea7"}}
				if i == 9876 || i >= 10_000 {
					page.Markdown += "\n\n\u7279\u4f8b \u91ca\u538b\u66f2\u7ebf and Cernunnos"
				}
				if err := tx.WikiPage.Create().SetID(page.ID).SetSpaceID(page.SpaceID).SetTitle(page.Title).
					SetDescription(page.Description).SetTags(page.Tags).SetDocument([]byte(`{"type":"doc","content":[{"type":"paragraph"}]}`)).
					SetCreatedAt(int64(i)).SetUpdatedAt(int64(i)).Exec(ctx); err != nil {
					return err
				}
				if err := service.indexPage(ctx, tx, &page); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	first, err := service.ListPages(ctx, "owner", space.ID, ListPagesInput{})
	if err != nil || len(first.Pages) != pageSize || first.NextCursor == "" {
		t.Fatalf("initial page: %v", err)
	}
	next, err := service.ListPages(ctx, "owner", space.ID, ListPagesInput{Cursor: first.NextCursor})
	if err != nil || len(next.Pages) != pageSize || next.Pages[0].ID <= first.Pages[len(first.Pages)-1].ID {
		t.Fatalf("catalog cursor: %v", err)
	}
	queries := []struct {
		query string
		n     int
	}{{"\u7ef4\u62a4", 20}, {"Status", 20}, {"\u91ca\u538b\u66f2\u7ebf", 1}, {"Cernunnos", 1}, {"\u7f3a\u5931\u6761\u76ee", 0}}
	for _, check := range queries {
		var elapsed []time.Duration
		var cursor string
		for range 20 {
			start := time.Now()
			result, err := service.Search(ctx, "owner", nil, check.query, "", 20)
			elapsed = append(elapsed, time.Since(start))
			if err != nil || len(result.Hits) != check.n || slices.ContainsFunc(result.Hits, func(hit SearchHit) bool { return hit.Page.SpaceID != space.ID }) {
				t.Fatalf("query %q: got %d hits, err=%v", check.query, len(result.Hits), err)
			}
			cursor = result.NextCursor
		}
		if check.n == 20 {
			result, err := service.Search(ctx, "owner", nil, check.query, cursor, 20)
			if cursor == "" || err != nil || len(result.Hits) != 20 || result.Hits[0].Page.ID == "scale_page_00000" {
				t.Fatalf("search cursor %q: count=%d, err=%v", check.query, len(result.Hits), err)
			}
		}
		slices.Sort(elapsed)
		if p95 := elapsed[18]; p95 >= 500*time.Millisecond {
			t.Errorf("search %q p95 %v exceeds 500ms", check.query, p95)
		} else {
			t.Logf("search %q p95 %v", check.query, p95)
		}
	}
	var listLatency []time.Duration
	for range 20 {
		start := time.Now()
		if _, err := service.ListPages(ctx, "owner", space.ID, ListPagesInput{}); err != nil {
			t.Fatal(err)
		}
		listLatency = append(listLatency, time.Since(start))
	}
	slices.Sort(listLatency)
	p95 := listLatency[18]
	if p95 >= 250*time.Millisecond {
		t.Errorf("list p95 %v exceeds 250ms", p95)
	} else {
		t.Logf("list p95 %v", p95)
	}
}
