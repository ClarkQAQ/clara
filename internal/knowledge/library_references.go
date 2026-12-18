package knowledge

import (
	"context"
	"slices"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikispace"
	"entgo.io/ent/dialect/sql"
)

type LibraryReference struct {
	SpaceID     string `sql:"library_space_id"`
	PageID      string `sql:"library_page_id"`
	SpaceName   string `sql:"space_name"`
	Title       string
	Description string
}

// ResolveLibraryReferences reads display metadata without opening Wiki documents.
func ResolveLibraryReferences(ctx context.Context, client *ent.Client, actor string, ids []string) ([]LibraryReference, error) {
	var result []LibraryReference
	for batch := range slices.Chunk(ids, 200) {
		var rows []LibraryReference
		err := client.File.Query().Where(file.PublicIDIn(batch...), file.KindEQ(string(blob.Knowledge)),
			file.LibraryHiddenEQ(false), file.LibraryKindIn("space", "page"), file.HasAccountWith(account.DisabledEQ(false))).
			Select(file.FieldLibrarySpaceID, file.FieldLibraryPageID).
			Modify(func(q *sql.Selector) {
				dialect := sql.Dialect(q.Dialect())
				space := dialect.Table(wikispace.Table).As("space")
				page := dialect.Table(wikipage.Table)
				grant := dialect.Table(storagegrant.Table)
				owner := space.C(wikispace.FieldOwnerID)
				node := space.C(wikispace.FieldStorageNodeID)
				q.Join(space).On(space.C(wikispace.FieldID), q.C(file.FieldLibrarySpaceID)).
					LeftJoin(page).OnP(sql.And(
					sql.ColumnsEQ(page.C(wikipage.FieldID), q.C(file.FieldLibraryPageID)),
					sql.ColumnsEQ(page.C(wikipage.FieldSpaceID), space.C(wikispace.FieldID)),
					sql.EQ(page.C(wikipage.FieldDeletedAt), 0),
				)).
					LeftJoin(grant).OnP(sql.And(
					sql.ColumnsEQ(grant.C(storagegrant.FieldNodeID), node),
					sql.ColumnsEQ(grant.C(storagegrant.FieldOwnerID), owner),
					sql.EQ(grant.C(storagegrant.FieldAccountID), actor),
					sql.GT(grant.C(storagegrant.FieldJoinedAt), 0),
				)).
					Where(sql.And(
						sql.ColumnsEQ(q.C(file.FieldAccountID), owner),
						sql.EQ(space.C(wikispace.FieldDeletedAt), 0),
						sql.Or(sql.EQ(owner, actor), sql.NotNull(grant.C(storagegrant.FieldID))),
						sql.Or(
							sql.And(sql.EQ(q.C(file.FieldLibraryKind), "space"), sql.ColumnsEQ(q.C(file.FieldID), node)),
							sql.And(sql.EQ(q.C(file.FieldLibraryKind), "page"), sql.NotNull(page.C(wikipage.FieldID))),
						),
					))
				name := space.C(wikispace.FieldName)
				q.AppendSelectAs(name, "space_name").
					AppendSelectAs("COALESCE("+page.C(wikipage.FieldTitle)+", "+name+")", "title").
					AppendSelectAs("COALESCE("+page.C(wikipage.FieldDescription)+", "+space.C(wikispace.FieldDescription)+")", "description")
			}).Scan(ctx, &rows)
		if err != nil {
			return nil, err
		}
		result = append(result, rows...)
	}
	return result, nil
}
