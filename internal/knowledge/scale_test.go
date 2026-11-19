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
	space, err := service.CreateSpace(ctx, "owner", "研发资料", "")
	if err != nil {
		t.Fatal(err)
	}
	private, err := service.CreateSpace(ctx, "other", "其他团队", "")
	if err != nil {
		t.Fatal(err)
	}
	const count = 10_020
	// Seed the same index and metadata used by Search and ListPages. Blob content
	// and re-indexing on edits are covered through the write workflow tests.
	notes := strings.Repeat("## 运维维护\n\n先核验线上服务、版本标记和数据库连接，再更新监控规则。 "+
		"Check deployment status, feature flags, audit logs, database pool, request latency and current alerts.\n\n", 75)
	for first := 0; first < count; first += 100 {
		if err := service.DB.Write(ctx, func(tx *ent.Tx) error {
			for i := first; i < min(first+100, count); i++ {
				parent := space.ID
				if i >= 10_000 {
					parent = private.ID
				}
				page := Page{ID: fmt.Sprintf("scale_page_%05d", i), SpaceID: parent,
					Title: fmt.Sprintf("运行手册 %05d", i), Description: "应用维护", Markdown: notes,
					Tags: []string{"运维", "生产"}}
				if i == 9876 || i >= 10_000 {
					page.Markdown += "\n\n特例 释压曲线 and Cernunnos"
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
	}{{"维护", 20}, {"Status", 20}, {"释压曲线", 1}, {"Cernunnos", 1}, {"缺失条目", 0}}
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
