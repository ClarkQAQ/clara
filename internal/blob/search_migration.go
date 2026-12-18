package blob

import (
	"context"
	"fmt"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/storageterm"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/wikisearchterm"
	"clara/internal/db/entstore"
	"entgo.io/ent/dialect/sql"
)

// Run before serving requests. Each batch can be repeated after an interrupted upgrade.
func (s *Store) migrateMetadataSearch(ctx context.Context) error {
	state, err := s.db.Installation.Query().Only(ctx)
	if err != nil || state.MetadataSearchMigrated {
		return err
	}
	// Each posting kept the highest weight for its term. A weight of 1 means
	// the term appeared exclusively in the body.
	if err := searchBatches(ctx, s.db, removeFileBodyTerms); err != nil {
		return err
	}
	if err := searchBatches(ctx, s.db, removeWikiBodyTerms); err != nil {
		return err
	}
	if err := searchBatches(ctx, s.db, s.migrateFileHeaders); err != nil {
		return err
	}
	if err := searchBatches(ctx, s.db, migrateTrashHeaders); err != nil {
		return err
	}
	return state.Update().SetMetadataSearchMigrated(true).Exec(ctx)
}

func searchBatches[ID int | int64](ctx context.Context, db *entstore.Store, batch func(context.Context, *ent.Tx, ID) (ID, error)) error {
	var after ID
	for {
		err := db.Write(ctx, func(tx *ent.Tx) error {
			var err error
			after, err = batch(ctx, tx, after)
			return err
		})
		if err != nil || after == 0 {
			return err
		}
	}
}

const termMigrationBatch = 4096

func removeFileBodyTerms(ctx context.Context, tx *ent.Tx, after int) (int, error) {
	ids, err := tx.StorageTerm.Query().Where(storageterm.IDGT(after), storageterm.WeightEQ(1)).
		Order(ent.Asc(storageterm.FieldID)).Limit(termMigrationBatch).IDs(ctx)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	last := ids[len(ids)-1]
	_, err = tx.StorageTerm.Delete().Where(storageterm.IDGT(after), storageterm.IDLTE(last), storageterm.WeightEQ(1)).Exec(ctx)
	return last, err
}

func removeWikiBodyTerms(ctx context.Context, tx *ent.Tx, after int) (int, error) {
	ids, err := tx.WikiSearchTerm.Query().Where(wikisearchterm.IDGT(after), wikisearchterm.WeightEQ(1)).
		Order(ent.Asc(wikisearchterm.FieldID)).Limit(termMigrationBatch).IDs(ctx)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	last := ids[len(ids)-1]
	_, err = tx.WikiSearchTerm.Delete().Where(wikisearchterm.IDGT(after), wikisearchterm.IDLTE(last), wikisearchterm.WeightEQ(1)).Exec(ctx)
	return last, err
}

func selectHeaderPrefix(sel *sql.Selector) {
	sel.AppendSelectAs(fmt.Sprintf("substr(%s, 1, %d)", sel.C(file.FieldSearchText), documentFrontmatterLimit), file.FieldSearchText)
}

// A moved or removed manifest could leave a stale copy on its old directory.
func restoreSkillHeaders(ctx context.Context, tx *ent.Tx, rows []*ent.File) error {
	type key struct{ owner, manifest string }
	var paths []predicate.File
	dirs := make(map[key]*ent.File)
	for _, node := range rows {
		if node.LibraryKind == "skill" {
			name := string(node.Path) + "/SKILL.md"
			node.SearchText = ""
			dirs[key{node.AccountID, name}] = node
			paths = append(paths, file.And(file.AccountIDEQ(node.AccountID), filePath(name)))
		}
	}
	if len(paths) == 0 {
		return nil
	}
	manifests, err := tx.File.Query().Where(file.KindEQ(string(SkillPacks)), file.Or(paths...)).
		Select(file.FieldAccountID, file.FieldPath).Modify(selectHeaderPrefix).All(ctx)
	if err != nil {
		return err
	}
	for _, manifest := range manifests {
		dirs[key{manifest.AccountID, string(manifest.Path)}].SearchText = manifest.SearchText
	}
	return nil
}

func (s *Store) migrateFileHeaders(ctx context.Context, tx *ent.Tx, after int64) (int64, error) {
	rows, err := tx.File.Query().Where(file.IDGT(after), file.Or(file.SearchTextNEQ(""), file.LibraryKindEQ("skill"))).
		Select(file.FieldID, file.FieldKind, file.FieldLibraryName, file.FieldLibraryKind, file.FieldSearchPath, file.FieldMeta, file.FieldAccountID, file.FieldPath).
		Modify(selectHeaderPrefix).Order(ent.Asc(file.FieldID)).Limit(fileBatchSize).All(ctx)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	if err := restoreSkillHeaders(ctx, tx, rows); err != nil {
		return 0, err
	}
	var clear []int64
	for _, node := range rows {
		node.SearchText = documentHeader([]byte(node.SearchText))
		if node.SearchText == "" && node.LibraryKind != "skill" {
			clear = append(clear, node.ID)
			continue
		}
		if err := tx.File.UpdateOneID(node.ID).SetSearchText(node.SearchText).Exec(ctx); err != nil {
			return 0, err
		}
		// Skill directories used to match their manifest only through the body index.
		if node.LibraryKind == "skill" || strings.HasSuffix(node.SearchPath, ".md") {
			if err := s.Scope(Scope(node.Kind)).indexNodeTerms(ctx, tx, node); err != nil {
				return 0, err
			}
		}
	}
	if len(clear) > 0 {
		err = tx.File.Update().Where(file.IDIn(clear...)).SetSearchText("").Exec(ctx)
	}
	return rows[len(rows)-1].ID, err
}

func migrateTrashHeaders(ctx context.Context, tx *ent.Tx, after int64) (int64, error) {
	rows, err := tx.TrashFile.Query().Where(trashfile.IDGT(after), trashfile.SearchTextNEQ("")).
		Select(trashfile.FieldID).Modify(selectHeaderPrefix).Order(ent.Asc(trashfile.FieldID)).Limit(fileBatchSize).All(ctx)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	var clear []int64
	for _, row := range rows {
		header := documentHeader([]byte(row.SearchText))
		if header == "" {
			clear = append(clear, row.ID)
		} else if err := tx.TrashFile.UpdateOneID(row.ID).SetSearchText(header).Exec(ctx); err != nil {
			return 0, err
		}
	}
	if len(clear) > 0 {
		err = tx.TrashFile.Update().Where(trashfile.IDIn(clear...)).SetSearchText("").Exec(ctx)
	}
	return rows[len(rows)-1].ID, err
}
