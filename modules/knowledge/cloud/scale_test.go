package knowledge

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/postgresfixture"
)

func TestWikiCatalogScale(t *testing.T) {
	if os.Getenv("CLARA_WIKI_SCALE_TEST") != "1" {
		t.Skip("set CLARA_WIKI_SCALE_TEST=1 to run the 10,000-page acceptance test")
	}
	t.Run("SQLite", func(t *testing.T) { measurePageCatalog(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { measurePageCatalog(t, postgresfixture.DSN(t)) })
}

func measurePageCatalog(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	service := editorFixture(t, dsn, 0)
	const count = 10_020
	// Seed ordinary Markdown files using the same indexing path as uploads.
	for first := 0; first < count; first += 100 {
		owner := "owner"
		if first >= 10_000 {
			owner = "other"
		}
		if err := service.Blobs.WriteKnowledge(ctx, owner, owner, func(tx *ent.Tx, w *blob.KnowledgeWriter) error {
			for i := first; i < min(first+100, count); i++ {
				tags := "Status"
				if i == 9876 || i >= 10_000 {
					tags += ", 压测曲线, Cernunnos"
				}
				name := fmt.Sprintf("运行手册 %05d", i)
				body := fmt.Sprintf("---\ntype: page\ntitle: %s\ndescription: 应用维护\ntags: [%s]\n---\nCheck deployment status.\n", name, tags)
				if err := w.Write("/"+name+".md", []byte(body)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	first, err := service.Blobs.LibraryListPage(ctx, "owner", blob.LibraryFilter{Category: "pages"}, 50)
	if err != nil || len(first.Entries) != 50 || first.NextCursor == "" {
		t.Fatalf("initial page: %v", err)
	}
	next, err := service.Blobs.LibraryListPage(ctx, "owner", blob.LibraryFilter{Category: "pages", Cursor: first.NextCursor}, 50)
	if err != nil || len(next.Entries) != 50 || next.Entries[0].ID == first.Entries[len(first.Entries)-1].ID {
		t.Fatalf("catalog cursor: %v", err)
	}
	queries := []struct {
		query string
		n     int
	}{{"\u7ef4\u62a4", 20}, {"Status", 20}, {"压测曲线", 1}, {"Cernunnos", 1}, {"deployment", 0}, {"\u7f3a\u5931\u6761\u76ee", 0}}
	for _, check := range queries {
		var elapsed []time.Duration
		var cursor string
		for range 20 {
			start := time.Now()
			result, err := service.Search(ctx, "owner", nil, check.query, "", 20)
			elapsed = append(elapsed, time.Since(start))
			if err != nil || len(result.Hits) != check.n || slices.ContainsFunc(result.Hits, func(hit SearchHit) bool { return strings.HasSuffix(hit.Page.Title, "10000") }) {
				t.Fatalf("query %q: got %d hits, err=%v", check.query, len(result.Hits), err)
			}
			cursor = result.NextCursor
		}
		if check.n == 20 {
			result, err := service.Search(ctx, "owner", nil, check.query, cursor, 20)
			if cursor == "" || err != nil || len(result.Hits) != 20 || result.Hits[0].Page.ID == "" {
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
		if _, err := service.Blobs.LibraryListPage(ctx, "owner", blob.LibraryFilter{Category: "pages"}, 50); err != nil {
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
