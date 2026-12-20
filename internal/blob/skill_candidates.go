package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"unicode/utf8"

	"clara/internal/db/ent"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/predicate"

	"entgo.io/ent/dialect/sql"
)

// SQLite can only fold ASCII case. Other-letter scripts such as Han have no case.
var skillSearchFragment = regexp.MustCompile(`[[:alnum:]\p{Lo}]{1,128}`)

type SkillCandidate struct {
	ID                                                int64
	EntryID, Directory, Location, ShareID, SharedName string
	Name, Title, Description                          string
	Tags                                              []string
	Size, ModifiedAt                                  int64
}

type skillDirectory struct {
	ID                                                 int64
	AccountID, PublicID, ShareID, Location, SharedName string
	Path                                               []byte
}

func (s *Store) visibleSkillDirectories(ctx context.Context, tx *ent.Tx, actor string, filter predicate.File, limit int) ([]skillDirectory, error) {
	a, err := s.libraryAccess(ctx, tx.Client(), actor)
	if err != nil {
		return nil, err
	}
	q := a.base(tx.Client(), "", false).Where(filter, file.MediaClassEQ("skill")).Order(ent.Asc(file.FieldID))
	if limit > 0 {
		q.Limit(limit)
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	var dirs []skillDirectory
	for _, row := range rows {
		dir := skillDirectory{ID: row.ID, AccountID: row.AccountID, PublicID: row.PublicID, Path: row.Path, Location: string(row.Path)}
		if row.AccountID != actor {
			var canEdit bool
			for _, share := range a.shares {
				if share.node.AccountID == row.AccountID && underPath(string(row.Path), string(share.node.Path)) && (dir.ShareID == "" || !canEdit && share.role == ShareEditor) {
					canEdit = share.role == ShareEditor
					dir.ShareID = share.node.PublicID
					dir.SharedName = path.Base(string(share.node.Path))
					dir.Location = viewPath("/", string(share.node.Path), string(row.Path))
				}
			}
			if dir.ShareID == "" {
				continue
			}
		}
		dirs = append(dirs, dir)
	}
	return dirs, nil
}

// SkillCandidates reads one bounded window. The next ID advances even when
// directories have lost their manifests or only match the prefilter.
func (s *Store) SkillCandidates(ctx context.Context, actor, query string, after int64, limit int) ([]SkillCandidate, int64, error) {
	var candidates []SkillCandidate
	var next int64
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		filter := file.IDGT(after)
		// Directory metadata mirrors the SKILL.md header. Escaped literals
		// must be matched after decoding the header.
		if word := skillSearchFragment.FindString(query); word != "" {
			filter = file.And(filter, file.Or(file.SearchPathContains(word), file.OkfHeaderContainsFold(word), file.OkfHeaderContains("\\")))
		}
		dirs, err := s.visibleSkillDirectories(ctx, tx, actor, filter, limit)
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

type SkillPath struct{ ShareID, Directory string }

func (s *Store) ResolveSkills(ctx context.Context, actor string, ids []string, paths []SkillPath) ([]SkillCandidate, error) {
	if len(ids)+len(paths) == 0 {
		return nil, nil
	}
	var result []SkillCandidate
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		var locations []predicate.File
		for _, item := range paths {
			owner, target := actor, path.Join("/", item.Directory)
			if item.ShareID != "" {
				access, err := resolveShareFile(ctx, tx.Client(), actor, item.ShareID, false)
				if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
					continue
				}
				if err != nil {
					return err
				}
				owner = access.node.AccountID
				target = path.Join(string(access.node.Path), target)
			}
			locations = append(locations, file.And(file.AccountIDEQ(owner), filePath(target)))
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
			dirs, err := s.visibleSkillDirectories(ctx, tx, actor, filter, 0)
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
	// Match exact, case-sensitive paths through the account/namespace/hash index.
	paths := make([]predicate.File, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, file.And(file.AccountIDEQ(dir.AccountID), filePath(string(dir.Path)+"/SKILL.md")))
	}
	var manifests []struct {
		AccountID  string `sql:"account_id"`
		Header     string `sql:"okf_header"`
		ModifiedAt int64  `sql:"modified_at"`
		Path       []byte
		Mode, Size int64
	}
	err := tx.File.Query().Where(file.NamespaceEQ(string(Space)), file.LibraryHiddenEQ(false), file.Or(paths...)).
		Select(file.FieldAccountID, file.FieldPath, file.FieldMode, file.FieldOkfHeader, file.FieldModifiedAt).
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
			Location: dir.Location, SharedName: dir.SharedName, Size: manifest.Size, ModifiedAt: manifest.ModifiedAt,
			Name: header.Name, Title: header.Title, Description: header.Description, Tags: header.Tags}
		if item.Name == "" || utf8.RuneCountInString(item.Name) > 120 {
			item.Name = item.Directory
		}
		if dir.AccountID != actor {
			item.ShareID = dir.ShareID
		}
		candidates = append(candidates, item)
	}
	return candidates, nil
}
