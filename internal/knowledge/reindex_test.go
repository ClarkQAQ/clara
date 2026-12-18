package knowledge

import (
	"testing"

	"clara/internal/db/ent/wikisearchdocument"
	"clara/internal/db/ent/wikisearchterm"
	"clara/internal/testutil/postgresfixture"
)

func TestWikiRepairSearchIndex(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseRepairSearchIndex(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { exerciseRepairSearchIndex(t, postgresfixture.DSN(t)) })
}

func exerciseRepairSearchIndex(t *testing.T, databaseURL string) {
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 8192)
	space, err := service.CreateSpace(ctx, "owner", "\u53ef\u9760\u6027\u624b\u518c", "")
	if err != nil {
		t.Fatal(err)
	}
	const target = "\u91cd\u5efa\u6d41\u7a0b"
	var deleted Page
	for _, title := range []string{"\u7b2c\u4e00\u7ae0", "\u7b2c\u4e8c\u7ae0", "\u5df2\u5f52\u6863"} {
		deleted, err = service.CreatePage(ctx, "owner", space.ID, CreatePageInput{
			Title: title, Description: target, Markdown: "# bodyonly\n",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := service.DeletePage(ctx, "owner", space.ID, deleted.ID); err != nil {
		t.Fatal(err)
	}
	usageBefore, err := service.Blobs.Usage(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DB.WikiSearchDocument.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DB.WikiSearchTerm.Delete().Where(wikisearchterm.TermEQ("\u91cd\u5efa")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	// Search repair must work without object storage.
	metadata := New(service.DB, nil)
	for _, test := range []struct{ limit, repaired, hits int }{{1, 1, 1}, {50, 1, 2}, {50, 0, 2}} {
		repaired, err := metadata.RepairSearchIndex(ctx, test.limit)
		if err != nil || repaired != test.repaired {
			t.Fatalf("repair, limit %d = %d, %v", test.limit, repaired, err)
		}
		search, err := metadata.Search(ctx, "owner", []Reference{{SpaceID: space.ID}}, target, "", 20)
		if err != nil || len(search.Hits) != test.hits {
			t.Fatalf("search after repair = %+v, %v", search, err)
		}
		for _, hit := range search.Hits {
			if hit.Page.ID == deleted.ID || hit.Snippet != target || hit.Page.Markdown != "" || hit.Page.Document != nil {
				t.Fatalf("unexpected repaired hit = %+v", hit)
			}
		}
	}
	if body, err := metadata.Search(ctx, "owner", nil, "bodyonly", "", 20); err != nil || len(body.Hits) != 0 {
		t.Fatalf("body indexed after repair: %+v, %v", body, err)
	}
	indexed, err := service.DB.WikiSearchDocument.Query().Where(wikisearchdocument.PageIDEQ(deleted.ID)).Exist(ctx)
	if err != nil || indexed {
		t.Fatalf("trashed page unexpectedly reindexed: %v, %v", indexed, err)
	}
	if used, err := service.Blobs.Usage(ctx, "owner"); err != nil || used != usageBefore {
		t.Fatalf("repair changed owner quota from %d to %d: %v", usageBefore, used, err)
	}
}
