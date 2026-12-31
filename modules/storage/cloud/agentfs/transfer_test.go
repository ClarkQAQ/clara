package agentfs

import (
	"errors"
	"io/fs"
	"testing"

	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/sharing/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/testutil/sharefixture"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

func TestTransferMaintainsSharedAccess(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	if err := store.Write(ctx, "one", "/shared/source/note", []byte("shared"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	dir, err := store.Stat(ctx, "one", "/shared")
	if err != nil {
		t.Fatal(err)
	}
	link := sharefixture.Create(t, ctx, store, "one", sharing.ShareTarget{EntryID: dir.ID}, blob.ShareViewer)
	sharefixture.Accept(t, ctx, store, "two", link)
	files := Files{Store: store, Account: "two", RemoteAllowed: true, Cwd: DefaultCwd}
	tools := files.Tools()
	root := "local:///shared/" + dir.ID
	if result := invoke(t, tools.Move(), map[string]any{"from": root + "/source", "to": "blocked"}); !result.IsError {
		t.Fatal("viewer moved shared source")
	}
	if _, err := store.Stat(ctx, "two", "/blocked"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("published before checking permissions: %v", err)
	}
	if result := invoke(t, tools.Copy(), map[string]any{"from": root + "/source", "to": "copied"}); result.IsError {
		t.Fatal(result.Content)
	}
	if _, err := store.UpdateMember(ctx, "one", dir.ID, "two", blob.ShareEditor); err != nil {
		t.Fatal(err)
	}
	for _, input := range []map[string]any{
		{"from": root + "/source", "to": root + "/intermediate/renamed"},
		{"from": root + "/intermediate/renamed", "to": "received"},
		{"from": "received", "to": root + "/direct"},
		{"from": root + "/direct", "to": "received"},
		{"from": "received", "to": root + "/new/location"},
		{"from": "copied", "to": root + "/new/location", "overwrite": true},
	} {
		if result := invoke(t, tools.Move(), input); result.IsError {
			t.Fatalf("%v: %s", input, result.Content)
		}
	}
	if body, err := store.Read(ctx, "one", "/shared/new/location/note"); err != nil || string(body) != "shared" {
		t.Fatalf("shared content=%q, err=%v", body, err)
	}
	if _, err := store.Stat(ctx, "one", "/shared/source"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("shared source not removed: %v", err)
	}
	for _, name := range []string{"/received", "/copied"} {
		if _, err := store.Stat(ctx, "two", name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("local source %s not removed: %v", name, err)
		}
	}
}

func TestTransferSingleFileMounts(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	files := Files{Store: store, Account: "one", Cwd: DefaultCwd, WorkspaceOptions: WorkspaceOptions{ShowHomeGreetings: true}}
	if err := store.Write(ctx, "one", "/src", []byte("hello"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	tools := files.Tools()
	if result := invoke(t, tools.Copy(), map[string]any{"from": "src", "to": "local://" + HomeGreetingsPath}); result.IsError {
		t.Fatal(result.Content)
	}
	if result := invoke(t, tools.Copy(), map[string]any{"from": "src", "to": "local://" + HomeGreetingsPath}); !result.IsError {
		t.Fatal("silent overwrite of existing mount")
	}
	if result := invoke(t, tools.Move(), map[string]any{"from": "local://" + HomeGreetingsPath, "to": "local://" + MemoryPath, "overwrite": true}); result.IsError {
		t.Fatal(result.Content)
	}
	if body, err := files.namespace().Read(ctx, MemoryPath); err != nil || string(body) != "hello" {
		t.Fatalf("mount = %q, %v", body, err)
	}
	if result := invoke(t, tools.Move(), map[string]any{"from": "local://" + MemoryPath, "to": "unavailable"}); !result.IsError {
		t.Fatal("moved a protected source")
	}
}

// Replacing a file twice can restore its digest, size and modification time.
// The transfer must consume the original revision even during the intervening edit.
func TestTransferSnapshotReadsOriginalAcrossABA(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const item = "/src/child"
	write := func(body string) {
		t.Helper()
		if err := store.Write(ctx, "one", item, []byte(body), 0600, true, true); err != nil {
			t.Fatal(err)
		}
	}
	write("AAA")
	entry, err := store.Stat(ctx, "one", item)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.PrepareTransferSource(ctx, "one", "/src")
	if err != nil {
		t.Fatal(err)
	}
	files := Files{Store: store, Account: "one", Cwd: DefaultCwd, moving: &movingSource{"/mnt/src", snapshot}}
	write("BBB")
	if err := store.Write(ctx, "one", "/src/extra", []byte("new"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	opts := corefs.TransferOptions{
		Move: true,
		CheckSource: func() error {
			write("AAA")
			if err := store.SetMetadata(ctx, "one", item, nil, &entry.Modified); err != nil {
				return err
			}
			if err := store.Remove(ctx, "one", "/src/extra", false); err != nil {
				return err
			}
			return snapshot.Check(ctx)
		},
		RemoveSource: func() error { return snapshot.Remove(ctx) },
	}
	if err := corefs.TransferTree(ctx, accountTransfer{files}, "/mnt/src", "/mnt/dst", opts, true); err != nil {
		t.Fatal(err)
	}
	if data, err := store.Read(ctx, "one", "/dst/child"); err != nil || string(data) != "AAA" {
		t.Fatalf("transferred wrong content %q: %v", data, err)
	}
	for _, name := range []string{"/src", "/dst/extra"} {
		if _, err := store.Stat(ctx, "one", name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("unexpected entry %s: %v", name, err)
		}
	}
}

func TestTransferRejectsNestedShareAliases(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = "/Team/Nested/child/item"
	if err := store.Write(ctx, "one", name, []byte("keep"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	share := func(folder string) string {
		t.Helper()
		entry, err := store.Stat(ctx, "one", folder)
		if err != nil {
			t.Fatal(err)
		}
		sharefixture.Join(t, ctx, store, "one", "two", sharing.ShareTarget{EntryID: entry.ID}, blob.ShareEditor)
		return "local:///shared/" + entry.ID
	}
	outer := share("/Team") + "/Nested"
	inner := share("/Team/Nested")
	files := Files{Store: store, Account: "two", Cwd: DefaultCwd, RemoteAllowed: true}
	tools := files.Tools()
	for _, command := range []tool.Tool{tools.Copy(), tools.Move()} {
		for _, pair := range [][2]string{
			{outer + "/child", inner + "/child"},
			{inner + "/child", outer},
			{outer, inner + "/child/new"},
		} {
			if result := invoke(t, command, map[string]any{"from": pair[0], "to": pair[1], "overwrite": true}); !result.IsError {
				t.Fatalf("allowed overlapping %s: %v", command.Info().Name, pair)
			}
		}
	}
	if body, err := store.Read(ctx, "one", name); err != nil || string(body) != "keep" {
		t.Fatalf("source changed: %q, %v", body, err)
	}
	if result := invoke(t, tools.Move(), map[string]any{"from": inner + "/child", "to": outer + "/new"}); result.IsError {
		t.Fatalf("disjoint move: %s", result.Content)
	}
}

func TestTransferRechecksShareAtReadAndCleanup(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	if err := store.Write(ctx, "one", "/team/src/item", []byte("keep"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	dir, err := store.Stat(ctx, "one", "/team")
	if err != nil {
		t.Fatal(err)
	}
	sharefixture.Join(t, ctx, store, "one", "two", sharing.ShareTarget{EntryID: dir.ID}, blob.ShareEditor)
	source, err := store.PrepareSharedTransferSource(ctx, "two", dir.ID, "/src")
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateMember(ctx, "one", dir.ID, "two", blob.ShareViewer); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Download(ctx, "/item"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("download after downgrade: %v", err)
	}
	if err := source.Check(ctx); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("check after downgrade: %v", err)
	}
	if err := source.Remove(ctx); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("remove after downgrade: %v", err)
	}
	if body, err := store.Read(ctx, "one", "/team/src/item"); err != nil || string(body) != "keep" {
		t.Fatalf("lost shared content: %q, %v", body, err)
	}
}

func TestCopyPreservesMetadataAcrossFileLimitOverrides(t *testing.T) {
	ctx := t.Context()
	store, _, db := workspaceStoreWithDB(t)
	settings, err := runtimesettings.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	store.UseRuntimeSettings(settings)
	const body = "%PDF-1.7 fixture data"
	const name = "/src/document.data"
	if err := store.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	tools := Files{Store: store, Account: "one", Cwd: DefaultCwd}.Tools()
	src, err := store.Stat(ctx, "one", name)
	if err != nil {
		t.Fatal(err)
	}
	if result := invoke(t, tools.SetMeta(), map[string]any{"path": "src/document.data", "meta": map[string]any{"tag": "kept"}, "base_revision": src.MetaRevision}); result.IsError {
		t.Fatal(result.Content)
	}
	var lastID string
	for _, limit := range []int64{0, int64(len(body)), int64(len(body)) - 1, 0} {
		settingsValue := settings.Current()
		settingsValue.Revision++
		settingsValue.Overrides.PDFBytes = limit
		settings.PublishCommitted(settingsValue)
		result := invoke(t, tools.Copy(), map[string]any{"from": "src", "to": "dst", "overwrite": true})
		reject := limit > 0 && limit < int64(len(body))
		if result.IsError != reject {
			t.Fatalf("limit %d: %+v", limit, result)
		}
		dst, err := store.Stat(ctx, "one", "/dst/document.data")
		if err != nil || dst.Meta["tag"] != "kept" || dst.ID == src.ID || (dst.ID == lastID) != reject {
			t.Fatalf("limit %d: destination %+v, %v", limit, dst, err)
		}
		lastID = dst.ID
	}
}
