package knowledge

import (
	"strings"
	"testing"

	"clara-cloud/ent/wikisearchdocument"
	"clara-cloud/ent/wikisearchterm"
	"clara-cloud/internal/testutil/postgresfixture"
)

func TestWikiRepairSearchIndex(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseRepairSearchIndex(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { exerciseRepairSearchIndex(t, postgresfixture.DSN(t)) })
}

func exerciseRepairSearchIndex(t *testing.T, databaseURL string) {
	ctx := t.Context()
	service := wikiFixture(t, databaseURL, 8192)
	space, err := service.CreateSpace(ctx, "owner", "可靠性手册", "")
	if err != nil {
		t.Fatal(err)
	}
	var deleted Page
	for _, title := range []string{"第一章", "第二章", "已归档"} {
		deleted, err = service.CreatePage(ctx, "owner", space.ID, CreatePageInput{
			Title: title, Markdown: "此章内容讲解重建流程。\n",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := service.DeletePage(ctx, "owner", space.ID, deleted.ID); err != nil {
		t.Fatal(err)
	}
	const target = "重建流程"
	usageBefore, err := service.Blobs.Usage(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DB.WikiSearchDocument.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DB.WikiSearchTerm.Delete().Where(wikisearchterm.TermEQ("重建")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ limit, repaired, hits int }{{1, 1, 1}, {50, 1, 2}, {50, 0, 2}} {
		repaired, err := service.RepairSearchIndex(ctx, test.limit)
		if err != nil || repaired != test.repaired {
			t.Fatalf("repair, limit %d = %d, %v", test.limit, repaired, err)
		}
		search, err := service.Search(ctx, "owner", []Reference{{SpaceID: space.ID}}, target, "", 20)
		if err != nil || len(search.Hits) != test.hits {
			t.Fatalf("search after repair = %+v, %v", search, err)
		}
		for _, hit := range search.Hits {
			if hit.Page.ID == deleted.ID || !strings.Contains(hit.Snippet, target) {
				t.Fatalf("unexpected repaired hit = %+v", hit)
			}
		}
	}
	indexed, err := service.DB.WikiSearchDocument.Query().Where(wikisearchdocument.PageIDEQ(deleted.ID)).Exist(ctx)
	if err != nil || indexed {
		t.Fatalf("trashed page unexpectedly reindexed: %v, %v", indexed, err)
	}
	if used, err := service.Blobs.Usage(ctx, "owner"); err != nil || used != usageBefore {
		t.Fatalf("repair changed owner quota from %d to %d: %v", usageBefore, used, err)
	}
}
