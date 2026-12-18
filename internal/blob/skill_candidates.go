package blob

import (
	"context"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/storagegrant"
	"entgo.io/ent/dialect/sql"
)

// SQLite can only fold ASCII case. Other-letter scripts such as Han have no case.
var skillSearchFragment = regexp.MustCompile(`[[:alnum:]\p{Lo}]{1,128}`)

type SkillCandidate struct {
	ID                                    int64
	EntryID, Directory, PackName, ShareID string
	Name, Title, Description              string
	Tags                                  []string
	Size, ModifiedAt                      int64
}

type skillDirectory struct {
	ID        int64
	AccountID string `sql:"account_id"`
	PublicID  string `sql:"public_id"`
	PackID    string `sql:"pack_id"`
	Path      []byte
}

func joinedSkillPack(grant *sql.SelectTable, node, owner, actor string) *sql.Predicate {
	return sql.And(
		sql.ColumnsEQ(grant.C(storagegrant.FieldNodeID), node),
		sql.ColumnsEQ(grant.C(storagegrant.FieldOwnerID), owner),
		sql.EQ(grant.C(storagegrant.FieldAccountID), actor),
		sql.GT(grant.C(storagegrant.FieldJoinedAt), 0),
	)
}

func visibleSkillDirectories(ctx context.Context, actor string, q *ent.FileQuery) ([]skillDirectory, error) {
	var dirs []skillDirectory
	err := q.Where(file.KindEQ(string(SkillPacks)), file.LibraryKindEQ("skill"),
		file.LibraryHiddenEQ(false), file.HasAccountWith(account.DisabledEQ(false))).
		Order(ent.Asc(file.FieldID)).
		Select(file.FieldID, file.FieldAccountID, file.FieldPublicID, file.FieldPath).
		Modify(func(sel *sql.Selector) {
			b := sql.Dialect(sel.Dialect())
			pack := b.Table(file.Table).As("pack")
			grant := b.Table(storagegrant.Table)
			owner := sel.C(file.FieldAccountID)
			sel.Join(pack).On(pack.C(file.FieldID), sel.C(file.FieldLibraryParentID))
			sel.LeftJoin(grant).OnP(joinedSkillPack(grant, pack.C(file.FieldID), owner, actor))
			sel.Where(sql.And(sql.ColumnsEQ(pack.C(file.FieldAccountID), owner),
				sql.EQ(pack.C(file.FieldLibraryKind), "skill_pack"), sql.EQ(pack.C(file.FieldLibraryHidden), false),
				sql.Or(sql.EQ(owner, actor), sql.NotNull(grant.C(storagegrant.FieldID)))))
			sel.AppendSelectAs(pack.C(file.FieldPublicID), "pack_id")
		}).Scan(ctx, &dirs)
	return dirs, err
}

// SkillCandidates reads one bounded window. The next ID advances even when
// directories have lost their manifests or only match the prefilter.
func (s *Store) SkillCandidates(ctx context.Context, actor, query string, after int64, limit int) ([]SkillCandidate, int64, error) {
	var candidates []SkillCandidate
	var next int64
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		q := tx.File.Query().Where(file.IDGT(after))
		// Directory metadata mirrors the SKILL.md header. Escaped literals
		// must be matched after decoding the header.
		if word := skillSearchFragment.FindString(query); word != "" {
			q.Where(file.Or(file.SearchPathContains(word), file.SearchTextContainsFold(word), file.SearchTextContains("\\")))
		}
		dirs, err := visibleSkillDirectories(ctx, actor, q.Limit(limit))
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

// SkillPath identifies a manifest in an owned or joined skill pack.
type SkillPath struct {
	PackName, ShareID, Directory string
}

func (s *Store) ResolveSkills(ctx context.Context, actor string, ids []string, paths []SkillPath) ([]SkillCandidate, error) {
	if len(ids)+len(paths) == 0 {
		return nil, nil
	}
	var result []SkillCandidate
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		var locations []predicate.File
		shared := make(map[string][]string)
		var packs []string
		for _, item := range paths {
			if item.ShareID == "" {
				locations = append(locations, file.And(file.AccountIDEQ(actor), filePath("/"+item.PackName+"/"+item.Directory)))
				continue
			}
			if _, ok := shared[item.ShareID]; !ok {
				packs = append(packs, item.ShareID)
			}
			shared[item.ShareID] = append(shared[item.ShareID], item.Directory)
		}
		for batch := range slices.Chunk(packs, fileBatchSize) {
			roots, err := tx.File.Query().Where(file.PublicIDIn(batch...), file.KindEQ(string(SkillPacks)),
				file.LibraryKindEQ("skill_pack"), file.LibraryHiddenEQ(false), file.HasAccountWith(account.DisabledEQ(false)),
				func(sel *sql.Selector) {
					grant := sql.Dialect(sel.Dialect()).Table(storagegrant.Table)
					sel.Join(grant).OnP(joinedSkillPack(grant, sel.C(file.FieldID), sel.C(file.FieldAccountID), actor))
				}).
				Select(file.FieldAccountID, file.FieldPublicID, file.FieldPath).All(ctx)
			if err != nil {
				return err
			}
			for _, root := range roots {
				for _, dir := range shared[root.PublicID] {
					locations = append(locations, file.And(file.AccountIDEQ(root.AccountID), filePath(string(root.Path)+"/"+dir)))
				}
			}
		}
		// Keep public ID and path hash lookups on their respective indexes.
		var filters []predicate.File
		for batch := range slices.Chunk(ids, fileBatchSize) {
			filters = append(filters, file.PublicIDIn(batch...))
		}
		for batch := range slices.Chunk(locations, fileBatchSize) {
			filters = append(filters, file.Or(batch...))
		}
		seen := make(map[int64]bool)
		for _, filter := range filters {
			dirs, err := visibleSkillDirectories(ctx, actor, tx.File.Query().Where(filter))
			if err != nil {
				return err
			}
			dirs = slices.DeleteFunc(dirs, func(dir skillDirectory) bool {
				duplicate := seen[dir.ID]
				seen[dir.ID] = true
				return duplicate
			})
			if len(dirs) == 0 {
				continue
			}
			items, err := loadSkillManifests(ctx, tx, actor, dirs)
			if err != nil {
				return err
			}
			result = append(result, items...)
		}
		return nil
	})
	return result, err
}

func loadSkillManifests(ctx context.Context, tx *ent.Tx, actor string, dirs []skillDirectory) ([]SkillCandidate, error) {
	// Match exact, case-sensitive paths through the account/kind/hash index.
	paths := make([]predicate.File, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, file.And(file.AccountIDEQ(dir.AccountID), filePath(string(dir.Path)+"/SKILL.md")))
	}
	var manifests []struct {
		AccountID  string `sql:"account_id"`
		Header     string `sql:"search_text"`
		ModifiedAt int64  `sql:"modified_at"`
		Path       []byte
		Mode, Size int64
	}
	err := tx.File.Query().Where(file.KindEQ(string(SkillPacks)), file.LibraryHiddenEQ(false), file.Or(paths...)).
		Select(file.FieldAccountID, file.FieldPath, file.FieldMode, file.FieldSearchText, file.FieldModifiedAt).
		Modify(func(sel *sql.Selector) {
			object := sql.Dialect(sel.Dialect()).Table(storedblob.Table)
			sel.Join(object).On(object.C(storedblob.FieldID), sel.C(file.FieldDigest)).AppendSelect(object.C(storedblob.FieldSize))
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
		manifest := manifests[i]
		header := readDocumentLabels(manifest.Header)
		item := SkillCandidate{ID: dir.ID, EntryID: dir.PublicID, Directory: path.Base(name),
			PackName: path.Base(path.Dir(name)), Size: manifest.Size, ModifiedAt: manifest.ModifiedAt,
			Name: header.Name, Title: header.Title, Description: header.Description, Tags: header.Tags}
		if item.Name == "" || utf8.RuneCountInString(item.Name) > 120 {
			item.Name = item.Directory
		}
		if dir.AccountID != actor {
			item.ShareID = dir.PackID
		}
		candidates = append(candidates, item)
	}
	return candidates, nil
}
