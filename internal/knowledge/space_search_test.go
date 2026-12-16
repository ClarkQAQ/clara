package knowledge

import (
	"errors"
	"io/fs"
	"slices"
	"testing"

	"clara/internal/blob"
	"clara/internal/testutil/postgresfixture"
	"clara/internal/testutil/sharefixture"
)

func TestSpaceSearchPagination(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { verifySpaceSearch(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { verifySpaceSearch(t, postgresfixture.DSN(t)) })
}

func verifySpaceSearch(t *testing.T, databaseURL string) {
	t.Helper()
	s := wikiFixture(t, databaseURL, 0)
	ctx := t.Context()
	create := func(actor, name, description string) Space {
		t.Helper()
		space, err := s.CreateSpace(ctx, actor, name, description)
		if err != nil {
			t.Fatal(err)
		}
		return space
	}
	create("owner", "Unrelated", "Archive")
	create("other", "Private plan", "")
	removed := create("owner", "Deleted plan", "")
	if err := s.DeleteSpace(ctx, "owner", removed.ID); err != nil {
		t.Fatal(err)
	}
	shared := create("editor", "Team", "Shared plan")
	link := sharefixture.Create(t, ctx, s.Blobs, "editor", blob.ShareTarget{SpaceID: shared.ID}, RoleViewer)
	sharefixture.Accept(t, ctx, s.Blobs, "owner", link)
	want := []string{
		shared.ID, create("owner", "Plan A", "").ID, create("owner", "Budget", "PLAN B").ID,
		create("owner", "Planning", "").ID, create("owner", "Team plan", "").ID,
	}
	slices.Sort(want)
	input := ListSpacesInput{Query: "  plan ", Limit: 3}
	first, err := s.ListSpacesPage(ctx, "owner", input)
	if err != nil || len(first.Spaces) != 3 || first.NextCursor == "" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	input.Cursor, input.Limit = first.NextCursor, 20
	last, err := s.ListSpacesPage(ctx, "owner", input)
	if err != nil || len(last.Spaces) != 2 || last.NextCursor != "" {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	for i, space := range append(first.Spaces, last.Spaces...) {
		if space.ID != want[i] || (space.ID == shared.ID && space.Role != RoleViewer) {
			t.Fatalf("space %d = %+v, want %s", i, space, want[i])
		}
	}
	for _, invalid := range []ListSpacesInput{{Cursor: first.NextCursor}, {Cursor: first.NextCursor, Query: "other"},
		{Cursor: first.NextCursor, Query: "plan", Trash: true}, {Limit: -1}, {Limit: pageSize + 1}} {
		if _, err := s.ListSpacesPage(ctx, "owner", invalid); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("invalid input %+v: %v", invalid, err)
		}
	}
	trash, err := s.ListSpacesPage(ctx, "owner", ListSpacesInput{Query: "plan", Trash: true})
	if err != nil || len(trash.Spaces) != 1 || trash.Spaces[0].ID != removed.ID {
		t.Fatalf("trash search = %+v, %v", trash, err)
	}
}
