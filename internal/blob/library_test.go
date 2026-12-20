package blob

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/trashitem"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/postgresfixture"
)

func openBlobTestDB(t *testing.T, root string) *entstore.Store {
	t.Helper()
	ctx := t.Context()
	var database *entstore.Store
	var err error
	if os.Getenv("TEST_POSTGRES_DSN") != "" {
		database, err = entstore.Initialize(ctx, entstore.Config{DataRoot: root, DatabaseURL: postgresfixture.DSN(t)})
	} else {
		database, err = testutil.Open(ctx, root)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func testLibrary(t *testing.T, quota int64) (*Store, *entstore.Store) {
	t.Helper()
	store, database := newTestLibrary(t)
	billingfixture.Enable(t, database, quota)
	return store, database
}

func newTestLibrary(t *testing.T) (*Store, *entstore.Store) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, TrashRetention: 2 * time.Hour}
	database := openBlobTestDB(t, cfg.DataRoot)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	store, err := New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	return store, database
}

func TestTrashPaginationAcrossIDFormats(t *testing.T) {
	store, database := testLibrary(t, 1<<20)
	ctx := t.Context()
	latest := time.Now().UTC().Truncate(time.Millisecond)
	boundary := latest.Add(-time.Minute)
	oldest := boundary.Add(-time.Minute)
	legacy := func(stamp time.Time) string {
		return "trash_" + stamp.Format("20060102T150405.000000000") + "_1234567890abcdef1234"
	}
	currentID, tiedID := id.New("trash"), id.New("trash")
	legacyBoundary, legacyOldest := legacy(boundary), legacy(oldest)
	for _, item := range []struct {
		key     string
		deleted time.Time
	}{
		{currentID, latest},
		{legacyBoundary, boundary},
		{tiedID, boundary},
		{legacyOldest, oldest},
	} {
		if err := database.TrashItem.Create().SetID(item.key).SetAccountID("one").SetNamespace(string(Space)).
			SetPath("/" + item.key).SetDirectory(false).SetSize(0).
			SetDeletedAt(item.deleted.UnixMilli()).SetExpiresAt(latest.Add(time.Hour).UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	list := func(cursor string, expected ...string) []TrashItem {
		t.Helper()
		rows, err := store.ListTrash(ctx, "one", cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, row := range rows {
			keys = append(keys, row.ID)
		}
		if !slices.Equal(keys, expected) {
			t.Fatalf("trash page for %q = %q, want %q", cursor, keys, expected)
		}
		return rows
	}
	first := list("", currentID, legacyBoundary)
	list(legacyBoundary, tiedID, legacyOldest)
	if err := database.TrashItem.DeleteOneID(legacyBoundary).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	list(first[1].Cursor(), tiedID, legacyOldest)
	list(legacyBoundary, tiedID, legacyOldest)
}

func TestTrashSearchBeforePagination(t *testing.T) {
	store, database := testLibrary(t, 1<<20)
	ctx := t.Context()
	now := time.Now()
	for index, item := range []struct {
		account, path string
		expired       bool
	}{
		{"one", "/备份/资料 Note.XML", false},
		{"one", "/无关.pdf", false},
		{"two", "/资料 Note 私有.pdf", false},
		{"one", "/资料 Note 已过期.pdf", true},
		{"one", "/备份/资料 NOTE.PNG", false},
	} {
		deletedAt := now.Add(-time.Duration(index+1) * time.Minute)
		expiresAt := now.Add(time.Hour)
		if item.expired {
			expiresAt = now.Add(-time.Second)
		}
		if err := database.TrashItem.Create().SetID(id.New("trash")).SetAccountID(item.account).SetNamespace(string(Space)).
			SetPath(item.path).SetDirectory(false).SetSize(0).SetDeletedAt(deletedAt.UnixMilli()).SetExpiresAt(expiresAt.UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	first, err := store.SearchTrash(ctx, "one", " 资料 nOtE ", "", 1)
	if err != nil || len(first) != 1 || first[0].Path != "/备份/资料 Note.XML" {
		t.Fatalf("first search page = %+v, %v", first, err)
	}
	second, err := store.SearchTrash(ctx, "one", "资料 nOtE", first[0].Cursor(), 5)
	if err != nil || len(second) != 1 || second[0].Path != "/备份/资料 NOTE.PNG" || second[0].LibraryKind() != "image" {
		t.Fatalf("second search page = %+v, %v", second, err)
	}
}

func TestTrashKeepsQuotaUntilExpiryAndRestoresWholeTree(t *testing.T) {
	store, database := testLibrary(t, 13)
	ctx := t.Context()
	if err := store.Write(ctx, "one", "/parent/reports/note", []byte("report"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateLibraryNode(ctx, "one", "folder", "Writing", "root"); err != nil {
		t.Fatal(err)
	}
	if err := store.Scope(Space).Write(ctx, "one", "/Writing/memo/context.txt", []byte("1234"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove(ctx, "one", "/parent/reports", false); !errors.Is(err, ErrDirectoryNotEmpty) {
		t.Fatalf("nonrecursive remove: %v", err)
	}
	if err := store.Remove(ctx, "one", "/parent/reports", true); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove(ctx, "one", "/parent", false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, "one", "/parent/reports"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted tree visible: %v", err)
	}
	if err := store.Write(ctx, "one", "/occupied", []byte("1234"), 0600, false, false); !errors.Is(err, ErrQuota) {
		t.Fatalf("trash or special files did not count toward quota: %v", err)
	}
	items, err := store.ListTrash(ctx, "one", "", 1)
	if err != nil || len(items) != 1 || items[0].Path != "/parent" {
		t.Fatalf("first page: %+v %v", items, err)
	}
	items, err = store.ListTrash(ctx, "one", items[0].ID, 1)
	if err != nil || len(items) != 1 || !items[0].Directory || items[0].Path != "/parent/reports" || items[0].Size != 6 ||
		items[0].ExpiresAt.Sub(items[0].DeletedAt) != store.TrashRetention() {
		t.Fatalf("second page: %+v %v", items, err)
	}
	entry := items[0]
	if err := store.RestoreTrash(ctx, "two", entry.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("restored other account's trash: %v", err)
	}
	if err := store.PurgeTrash(ctx, "two", entry.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("purged other account's trash: %v", err)
	}
	if err := store.Mkdir(ctx, "one", "/parent/reports", 0755, true); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreTrash(ctx, "one", entry.ID); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("restore did not reject a conflict: %v", err)
	}
	if err := store.Remove(ctx, "one", "/parent", true); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/parent", []byte("xyz"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreTrash(ctx, "one", entry.ID); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("restore did not report a parent file as a conflict: %v", err)
	}
	if err := store.Remove(ctx, "one", "/parent", false); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreTrash(ctx, "one", entry.ID); err != nil {
		t.Fatal(err)
	}
	body, err := store.Read(ctx, "one", "/parent/reports/note")
	if err != nil || string(body) != "report" {
		t.Fatalf("restored contents: %q %v", body, err)
	}
	if err := store.Remove(ctx, "one", "/parent", true); err != nil {
		t.Fatal(err)
	}
	if _, err := database.TrashItem.Update().Where(trashitem.AccountIDEQ("one")).
		SetExpiresAt(time.Now().Add(-time.Minute).UnixMilli()).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if used, err := store.Usage(ctx, "one"); err != nil || used != 4 {
		t.Fatalf("expired trash counted toward quota: %d %v", used, err)
	}
	items, err = store.ListTrash(ctx, "one", "", 50)
	if err != nil || len(items) != 0 {
		t.Fatalf("expired trash listed: %+v %v", items, err)
	}
	if err := store.CleanUnreferenced(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if count, err := database.TrashFile.Query().Where(trashfile.DigestNotNil()).Count(ctx); err != nil || count != 2 {
		t.Fatalf("GC discarded a still-referenced blob: %d %v", count, err)
	}
	if err := store.PurgeExpiredTrash(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.CleanUnreferenced(ctx, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if count, err := database.Blob.Query().Count(ctx); err != nil || count != 1 {
		t.Fatalf("purge did not release expired contents or removed a special file: %d %v", count, err)
	}
}

func TestSpecialFilesProtectionAndAtomicTreeReplacement(t *testing.T) {
	store, _ := testLibrary(t, 10)
	ctx := t.Context()
	rules := store.Scope(Instructions)
	skills := store.Scope(Space)
	if _, err := store.CreateLibraryNode(ctx, "one", "folder", "Writing", "root"); err != nil {
		t.Fatal(err)
	}
	for _, protected := range []func() error{
		func() error { return rules.Remove(ctx, "one", InstructionsPath, false) },
		func() error { return rules.Rename(ctx, "one", InstructionsPath, "/old") },
		func() error { return rules.Mkdir(ctx, "one", InstructionsPath, 0755, true) },
		func() error { return skills.Remove(ctx, "one", "/", true) },
		func() error { return skills.Rename(ctx, "one", "/", "/a") },
		func() error { return skills.Write(ctx, "one", "/", []byte("replace"), 0600, false, true) },
	} {
		if err := protected(); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("protected path: %v", err)
		}
	}
	if body, err := rules.Read(ctx, "one", InstructionsPath); err != nil || len(body) != 0 {
		t.Fatalf("empty global instructions: %q %v", body, err)
	}
	if err := rules.Write(ctx, "one", InstructionsPath, []byte("x"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(ctx, "one", InstructionsPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("global instructions leaked into ordinary scope: %v", err)
	}
	file := func(name, body string) []TreeFile {
		return []TreeFile{{Path: name, Body: []byte(body), Mode: 0600}}
	}
	const firstRoot = "/Writing/first"
	const secondRoot = "/Writing/second"
	first, err := skills.ReplaceTree(ctx, "one", firstRoot, file("/old/SKILL.md", "123"), "")
	if err != nil || first == "" {
		t.Fatalf("initial replacement: %q %v", first, err)
	}
	mode := fs.FileMode(0644)
	if err := skills.SetMetadata(ctx, "one", firstRoot+"/old/SKILL.md", &mode, nil); err != nil {
		t.Fatal(err)
	}
	updates := []TreeUpdate{
		{Root: firstRoot, Files: file("/SKILL.md", "first"), Expected: first},
		{Root: secondRoot, Files: file("/SKILL.md", "second")},
	}
	if err := skills.ReplaceTrees(ctx, "one", updates); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale replacement: %v", err)
	}
	versions, err := skills.TreeVersions(ctx, "one", []string{firstRoot, secondRoot})
	if err != nil || versions[firstRoot] == first || versions[secondRoot] != "" {
		t.Fatalf("partial or unchanged metadata version: %+v %v", versions, err)
	}
	updates[0].Expected = versions[firstRoot]
	if err := skills.ReplaceTrees(ctx, "one", updates); !errors.Is(err, ErrQuota) {
		t.Fatalf("quota violation: %v", err)
	}
	updates[1].Files = file("/SKILL.md", "two")
	if err := skills.ReplaceTrees(ctx, "one", updates); err != nil {
		t.Fatal(err)
	}
	trees, err := skills.ReadTrees(ctx, "one", []string{firstRoot, secondRoot})
	if err != nil || len(trees) != 2 || len(trees[firstRoot].Files) != 2 ||
		string(trees[firstRoot].Files[1].Body) != "first" || string(trees[secondRoot].Files[1].Body) != "two" {
		t.Fatalf("replacement snapshot: %+v %v", trees, err)
	}
	if _, err := skills.Read(ctx, "one", firstRoot+"/old/SKILL.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("overwrite retained an old resource: %v", err)
	}
	if err := skills.Remove(ctx, "one", firstRoot, true); err != nil {
		t.Fatal(err)
	}
	trash, err := store.ListTrash(ctx, "one", "", 50)
	if err != nil || len(trash) != 1 || trash[0].Path != firstRoot {
		t.Fatalf("skill deletion missing from trash: %+v %v", trash, err)
	}
	if used, err := store.Usage(ctx, "one"); err != nil || used != 9 {
		t.Fatalf("trash should retain quota: %d %v", used, err)
	}
}

func TestSnapshotSpecialHonorsTheOuterTransactionAndQuota(t *testing.T) {
	store, database := testLibrary(t, 8)
	ctx := t.Context()
	if _, err := store.CreateLibraryNode(ctx, "one", "folder", "Writing", "root"); err != nil {
		t.Fatal(err)
	}
	const source = MemoryPath
	if err := store.Scope(Memory).Write(ctx, "one", source, []byte("cat"), 0600, true, true); err != nil {
		t.Fatal(err)
	}
	destination := "/.agents/outputs/example/cat.png"
	snapshot := func(ctx context.Context, tx *ent.Tx, account, to string) error {
		return store.SnapshotSpecial(ctx, tx, account, Memory, source, to)
	}
	aborted := errors.New("abort")
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		if err := snapshot(ctx, tx, "one", destination); err != nil {
			return err
		}
		return aborted
	}); !errors.Is(err, aborted) {
		t.Fatalf("snapshot did not run: %v", err)
	}
	if _, err := store.Stat(ctx, "one", "/.agents"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("outer rollback left a partial snapshot: %v", err)
	}
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		return snapshot(ctx, tx, "one", destination)
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.Write(ctx, func(tx *ent.Tx) error {
		return snapshot(ctx, tx, "one", "/another.png")
	}); !errors.Is(err, ErrQuota) {
		t.Fatalf("snapshot not included in quota: %v", err)
	}
	body, err := store.Read(ctx, "one", destination)
	if err != nil || string(body) != "cat" {
		t.Fatalf("snapshot unreadable: %q %v", body, err)
	}
}

func TestRenameReplacingKeepsOriginalsOnFailureAndTrashesTarget(t *testing.T) {
	store, database := testLibrary(t, 14)
	ctx := t.Context()
	write := func(target *ScopedStore, name, body string) {
		t.Helper()
		if err := target.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
			t.Fatal(err)
		}
	}
	read := func(target *ScopedStore, name, want string) {
		t.Helper()
		got, err := target.Read(ctx, "one", name)
		if err != nil || string(got) != want {
			t.Fatalf("read %s: %q %v", name, got, err)
		}
	}
	space := store.Scope(Space)
	write(space, "/source/new", "new")
	write(space, "/target/old", "old")
	if err := space.Rename(ctx, "one", "/source", "/target"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("ordinary rename replaced an existing target: %v", err)
	}
	if err := space.RenameReplacing(ctx, "one", "/missing", "/target"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing source: %v", err)
	}
	if err := space.RenameReplacing(ctx, "one", "/source/new", "/target"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("different target type: %v", err)
	}
	if err := space.RenameReplacing(ctx, "one", "/target/old", "/target"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("target is ancestor of source: %v", err)
	}
	blocked := errors.New("rename blocked")
	blockRename := true
	database.File.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			if name, changed := mutation.Field("path"); blockRename && changed && mutation.Op() == ent.OpUpdateOne && string(name.([]byte)) == "/target" {
				return nil, blocked
			}
			return next.Mutate(ctx, mutation)
		})
	})
	if err := space.RenameReplacing(ctx, "one", "/source", "/target"); !errors.Is(err, blocked) {
		t.Fatalf("injected rename failure was ignored: %v", err)
	}
	read(space, "/source/new", "new")
	read(space, "/target/old", "old")
	items, err := store.ListTrash(ctx, "one", "", 20)
	if err != nil || len(items) != 0 {
		t.Fatalf("failed replacement wrote to trash: %+v %v", items, err)
	}
	blockRename = false
	if err := space.RenameReplacing(ctx, "one", "/source", "/target"); err != nil {
		t.Fatal(err)
	}
	read(space, "/target/new", "new")
	items, err = store.ListTrash(ctx, "one", "", 20)
	if err != nil || len(items) != 1 || items[0].Path != "/target" || !items[0].Directory || items[0].Size != 3 {
		t.Fatalf("replaced target missing from trash: %+v %v", items, err)
	}
	if err := space.Rename(ctx, "one", "/target", "/source"); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreTrash(ctx, "one", items[0].ID); err != nil {
		t.Fatal(err)
	}
	read(space, "/source/new", "new")
	read(space, "/target/old", "old")

	if _, err := store.CreateLibraryNode(ctx, "one", "folder", "Writing", "root"); err != nil {
		t.Fatal(err)
	}
	skills := store.Scope(Space)
	write(skills, "/Writing/old/SKILL.md", "old")
	write(skills, "/Writing/new/SKILL.md", "new")
	if err := skills.RenameReplacing(ctx, "one", "/Writing/new", "/Writing/old"); err != nil {
		t.Fatal(err)
	}
	read(skills, "/Writing/old/SKILL.md", "new")
	items, err = store.ListTrash(ctx, "one", "", 20)
	if err != nil || len(items) != 1 || items[0].Path != "/Writing/old" {
		t.Fatalf("replacement missing from trash: %+v %v", items, err)
	}
	if used, err := store.Usage(ctx, "one"); err != nil || used != 12 {
		t.Fatalf("trash should retain quota: %d %v", used, err)
	}
}
