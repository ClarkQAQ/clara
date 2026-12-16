package blob

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"regexp"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/storagegrant"
	"entgo.io/ent/dialect/sql"
)

const SkillHeaderLimit = 8192

// SQLite can only fold ASCII case. Other-letter scripts such as Han have no case.
var skillSearchFragment = regexp.MustCompile(`[[:alnum:]\p{Lo}]{1,128}`)

func skillHeaderColumn(sel *sql.Selector) string {
	return fmt.Sprintf("substr(%s, 1, %d)", sel.C(file.FieldSearchText), SkillHeaderLimit)
}

type SkillCandidate struct {
	ID                                    int64
	EntryID, Directory, PackName, ShareID string
	Header                                string
	Size                                  int64
}

type skillDirectory struct {
	ID        int64
	AccountID string `sql:"account_id"`
	PublicID  string `sql:"public_id"`
	PackID    string `sql:"pack_id"`
	Path      []byte
}

// SkillCandidates reads one bounded window. The next ID advances even when
// directories have lost their manifests or only the document body matched.
func (s *Store) SkillCandidates(ctx context.Context, actor, query string, after int64, limit int) ([]SkillCandidate, int64, error) {
	var candidates []SkillCandidate
	var next int64
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		q := tx.File.Query().Where(file.KindEQ(string(SkillPacks)), file.LibraryKindEQ("skill"),
			file.LibraryHiddenEQ(false), file.IDGT(after), file.HasAccountWith(account.DisabledEQ(false)))
		// Directory search text mirrors SKILL.md. Use a literal fragment as a
		// prefilter, allowing escaped headers and older unindexed directories.
		if word := skillSearchFragment.FindString(query); word != "" {
			q.Where(func(sel *sql.Selector) {
				header := skillHeaderColumn(sel)
				sel.Where(sql.Or(sql.Contains(sel.C(file.FieldSearchPath), word), sql.ContainsFold(header, word),
					sql.Contains(header, "\\"), sql.EQ(sel.C(file.FieldSearchText), "")))
			})
		}
		var dirs []skillDirectory
		err := q.Order(ent.Asc(file.FieldID)).Limit(limit).
			Select(file.FieldID, file.FieldAccountID, file.FieldPublicID, file.FieldPath).
			Modify(func(sel *sql.Selector) {
				b := sql.Dialect(sel.Dialect())
				pack := b.Table(file.Table).As("pack")
				grant := b.Table(storagegrant.Table)
				owner := sel.C(file.FieldAccountID)
				sel.Join(pack).On(pack.C(file.FieldID), sel.C(file.FieldLibraryParentID))
				sel.LeftJoin(grant).OnP(sql.And(
					sql.ColumnsEQ(grant.C(storagegrant.FieldNodeID), pack.C(file.FieldID)),
					sql.ColumnsEQ(grant.C(storagegrant.FieldOwnerID), owner),
					sql.EQ(grant.C(storagegrant.FieldAccountID), actor), sql.GT(grant.C(storagegrant.FieldJoinedAt), 0),
				))
				sel.Where(sql.And(sql.ColumnsEQ(pack.C(file.FieldAccountID), owner),
					sql.EQ(pack.C(file.FieldLibraryKind), "skill_pack"), sql.EQ(pack.C(file.FieldLibraryHidden), false),
					sql.Or(sql.EQ(owner, actor), sql.NotNull(grant.C(storagegrant.FieldID)))))
				sel.AppendSelectAs(pack.C(file.FieldPublicID), "pack_id")
			}).Scan(ctx, &dirs)
		if err != nil || len(dirs) == 0 {
			return err
		}
		if len(dirs) == limit {
			next = dirs[len(dirs)-1].ID
		}
		candidates, err = loadSkillManifests(ctx, tx, actor, dirs)
		return err
	})
	return candidates, next, err
}

func loadSkillManifests(ctx context.Context, tx *ent.Tx, actor string, dirs []skillDirectory) ([]SkillCandidate, error) {
	// Match exact, case-sensitive paths through the account/kind/hash index.
	paths := make([]predicate.File, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, file.And(file.AccountIDEQ(dir.AccountID), filePath(string(dir.Path)+"/SKILL.md")))
	}
	var manifests []struct {
		AccountID  string `sql:"account_id"`
		Header     string
		Path       []byte
		Mode, Size int64
	}
	err := tx.File.Query().Where(file.KindEQ(string(SkillPacks)), file.Or(paths...)).
		Select(file.FieldAccountID, file.FieldPath, file.FieldMode).
		Modify(func(sel *sql.Selector) {
			object := sql.Dialect(sel.Dialect()).Table(storedblob.Table)
			sel.Join(object).On(object.C(storedblob.FieldID), sel.C(file.FieldDigest)).
				AppendSelect(object.C(storedblob.FieldSize)).
				AppendSelectAs(skillHeaderColumn(sel), "header")
		}).Scan(ctx, &manifests)
	if err != nil {
		return nil, err
	}
	type key struct{ owner, dir string }
	byDir := make(map[key]int, len(manifests))
	for i, manifest := range manifests {
		if fs.FileMode(manifest.Mode).IsRegular() {
			byDir[key{manifest.AccountID, path.Dir(string(manifest.Path))}] = i
		}
	}
	var candidates []SkillCandidate
	for _, dir := range dirs {
		name := string(dir.Path)
		i, ok := byDir[key{dir.AccountID, name}]
		if !ok {
			continue
		}
		item := SkillCandidate{ID: dir.ID, EntryID: dir.PublicID, Directory: path.Base(name),
			PackName: path.Base(path.Dir(name)), Header: manifests[i].Header, Size: manifests[i].Size}
		if dir.AccountID != actor {
			item.ShareID = dir.PackID
		}
		candidates = append(candidates, item)
	}
	return candidates, nil
}
