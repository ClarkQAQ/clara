package blob

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"clara/internal/db/ent/storagechange"
)

func TestSkillPackRolesAndDurableHistory(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	pack, err := store.CreatePack(ctx, "one", SkillPacks, "Writing")
	if err != nil {
		t.Fatal(err)
	}
	standalone := store.Scope(Skills)
	if err := standalone.Write(ctx, "one", "/memo/SKILL.md", []byte("personal"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	individual, err := standalone.Stat(ctx, "one", "/memo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InviteMember(ctx, "one", individual.ID, "two@example.test", ShareViewer); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("standalone share = %v", err)
	}
	legacyID, _ := storageID(individual.ID)
	if err := database.StorageGrant.Create().SetNodeID(legacyID).SetOwnerID("one").SetAccountID("two").SetRole(ShareViewer).
		SetCreatedAt(1).SetJoinedAt(2).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if shares, err := store.ListShared(ctx, "two"); err != nil || len(shares) != 0 {
		t.Fatalf("legacy grant visible: %+v, %v", shares, err)
	}
	if err := store.TransferPackItems(ctx, "one", pack.ID, []string{"/memo"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InviteMember(ctx, "one", pack.ID, "two@example.test", ShareViewer); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PackList(ctx, "two", pack.ID, "/"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("pending pack read = %v", err)
	}
	if err := store.RespondToInvite(ctx, "two", pack.ID, true); err != nil {
		t.Fatal(err)
	}
	const manifest = "/memo/SKILL.md"
	if err := store.SharedWrite(ctx, "two", pack.ID, manifest, []byte("viewer"), 0600, false, true, ""); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("viewer write = %v", err)
	}
	if _, err := store.UpdateMember(ctx, "one", pack.ID, "two", ShareEditor); err != nil {
		t.Fatal(err)
	}
	if err := store.DeletePack(ctx, "two", pack.ID); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("editor pack deletion = %v", err)
	}
	if err := store.SharedWrite(ctx, "two", pack.ID, manifest, []byte("editor"), 0600, false, true, ""); err != nil {
		t.Fatal(err)
	}
	activity := database.StorageChange.Query().Where(storagechange.AccountIDEQ("two"), storagechange.ScopeEQ(shareActivity))
	activityCount, err := activity.Clone().Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RenamePack(ctx, "one", pack.ID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	if count, err := activity.Count(ctx); err != nil || count != activityCount+1 {
		t.Fatalf("rename did not refresh incoming shares: before %d, after %d, error %v", activityCount, count, err)
	}
	body, _, err := store.PackReadVersion(ctx, "one", pack.ID, manifest)
	if err != nil || string(body) != "editor" {
		t.Fatalf("owner renamed live pack read = %q, %v", body, err)
	}
	personal, err := standalone.Read(ctx, "one", "/memo/SKILL.md")
	if err != nil || string(personal) != "personal" {
		t.Fatalf("copy modified personal source = %q, %v", personal, err)
	}
	changes, err := store.PackHistory(ctx, "one", pack.ID, 0, 2)
	if err != nil || len(changes) != 2 || changes[0].Operation != "rename" || changes[1].ActorID != "two" ||
		!slices.Equal(changes[1].Paths, []string{manifest}) {
		t.Fatalf("pack history = %+v, %v", changes, err)
	}
	if err := store.DeletePack(ctx, "one", pack.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetPack(ctx, "two", pack.ID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted pack visible = %v", err)
	}
	if err := store.PurgeExpiredTrash(ctx, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	newPack, err := store.CreatePack(ctx, "one", SkillPacks, "Renamed")
	if err != nil || newPack.ID == pack.ID {
		t.Fatalf("pack ID reused: %+v, %v", newPack, err)
	}
	changes, err = store.PackHistory(ctx, "one", pack.ID, 0, 10)
	if err != nil || len(changes) != 5 || changes[0].Operation != "delete" {
		t.Fatalf("deleted pack history = %+v, %v", changes, err)
	}
	if changes, err := store.PackHistory(ctx, "one", newPack.ID, 0, 10); err != nil || len(changes) != 1 || changes[0].Operation != "create" {
		t.Fatalf("history crossed pack identities: %+v, %v", changes, err)
	}
}

func TestStickerPackMergeAndAtomicMove(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	gif, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	if err != nil {
		t.Fatal(err)
	}
	pack, err := store.CreatePack(ctx, "one", StickerPacks, "Reactions")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InviteMember(ctx, "one", pack.ID, "two@example.test", ShareEditor); err != nil {
		t.Fatal(err)
	}
	if err := store.RespondToInvite(ctx, "two", pack.ID, true); err != nil {
		t.Fatal(err)
	}
	image := TreeFile{Path: "/nested/hi.gif", Mode: 0600, Body: gif}
	version, conflicts, err := store.PackStickerImportState(ctx, "two", pack.ID, []string{image.Path})
	if err != nil || version == "" || len(conflicts) != 0 {
		t.Fatalf("sticker import state = %q %q, %v", version, conflicts, err)
	}
	if err := store.MergePackStickerTree(ctx, "two", pack.ID, []TreeFile{image}, version); err != nil {
		t.Fatal(err)
	}
	if err := store.MergePackStickerTree(ctx, "two", pack.ID, []TreeFile{image}, version); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale import = %v", err)
	}
	if err := store.SharedWrite(ctx, "two", pack.ID, "/bad.gif", []byte("not an image"), 0600, false, false, ""); !errors.Is(err, ErrInvalidSticker) {
		t.Fatalf("invalid shared upload = %v", err)
	}
	source := store.Scope(Stickers)
	if err := source.Write(ctx, "two", "/local.gif", gif, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.TransferPackItems(ctx, "two", pack.ID, []string{"/local.gif", "/missing.gif"}, true); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("atomic move with missing source = %v", err)
	}
	before, err := source.Stat(ctx, "two", "/local.gif")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.TransferPackItems(ctx, "two", pack.ID, []string{"/local.gif"}, true); err != nil {
		t.Fatal(err)
	}
	entry, err := store.PackStat(ctx, "one", pack.ID, "/local.gif")
	if err != nil || entry.ID != before.ID {
		t.Fatalf("move lost the original file node = %+v, %v", entry, err)
	}
	if _, err := source.Stat(ctx, "two", "/local.gif"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("moved source remained = %v", err)
	}
	content, err := store.SharedStickerDownloadMetadata(ctx, "two", pack.ID, image.Path)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := store.ReadDownload(ctx, content); err != nil || !bytes.Equal(body, gif) {
		t.Fatalf("merged sticker read = %q, %v", body, err)
	}
	if changes, err := store.PackHistory(ctx, "one", pack.ID, 0, 10); err != nil || len(changes) != 3 || changes[0].Operation != "move" ||
		changes[1].Operation != "import" || changes[1].ActorID != "two" || !slices.Equal(changes[1].Paths, []string{"/nested", image.Path}) {
		t.Fatalf("sticker history = %+v, %v", changes, err)
	}
}

func TestSharedPackUploadCompletesForEditor(t *testing.T) {
	store, database := testLibrary(t, 0)
	ctx := t.Context()
	pack, err := store.CreatePack(ctx, "one", StickerPacks, "Reactions")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InviteMember(ctx, "one", pack.ID, "two@example.test", ShareEditor); err != nil {
		t.Fatal(err)
	}
	if err := store.RespondToInvite(ctx, "two", pack.ID, true); err != nil {
		t.Fatal(err)
	}
	gif, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	if err != nil {
		t.Fatal(err)
	}
	body, err := StageContent(ctx, bytes.NewReader(gif), int64(len(gif)))
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	newSession := func(id string) UploadSession {
		t.Helper()
		expires := time.Now().Add(time.Minute).UnixMilli()
		if err := database.BlobTransfer.Create().SetID(id).SetAccountID("two").SetKind(transferUpload).SetBucket("test").
			SetObjectKey(id).SetExpiresAt(expires).SetCleanupAt(expires).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		return UploadSession{ID: id, Account: "two"}
	}
	upload := func(ctx context.Context) (string, error) {
		return store.PackWriteStaged(ctx, "two", pack.ID, "/wave.gif", body, false, "")
	}
	session := newSession("editor-upload")
	revision, err := store.CompleteUpload(ctx, session, upload)
	if err != nil || revision == "" {
		t.Fatalf("editor upload completion = %q, %v", revision, err)
	}
	if received, err := store.CompleteUpload(ctx, session, upload); err != nil || received != revision {
		t.Fatalf("editor upload retry = %q, %v", received, err)
	}
	if changes, err := store.PackHistory(ctx, "one", pack.ID, 0, 10); err != nil || len(changes) != 2 || changes[0].ActorID != "two" {
		t.Fatalf("editor upload history = %+v, %v", changes, err)
	}
	if _, err := store.UpdateMember(ctx, "one", pack.ID, "two", ShareViewer); err != nil {
		t.Fatal(err)
	}
	blocked := newSession("viewer-upload")
	if _, err := store.CompleteUpload(ctx, blocked, upload); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("viewer upload completion = %v", err)
	}
	if row, err := database.BlobTransfer.Get(ctx, blocked.ID); err != nil || row.Completed {
		t.Fatalf("viewer upload receipt = %+v, %v", row, err)
	}
}

func TestSkillPackArchiveCompatiblePathsAndManifest(t *testing.T) {
	store, _ := testLibrary(t, 0)
	ctx := t.Context()
	pack, err := store.CreatePack(ctx, "one", SkillPacks, "Writing")
	if err != nil {
		t.Fatal(err)
	}
	scope := store.Scope(SkillPacks)
	for _, name := range []string{"/Writing/loose.md", "/Writing/__MACOSX/SKILL.md", "/Writing/draft/.DS_Store", "/Writing/draft/bad:name", "/Writing/draft/\tname"} {
		if err := scope.Write(ctx, "one", name, []byte("file"), 0600, true, false); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("unexportable path %q = %v", name, err)
		}
	}
	if err := store.ReplacePackTrees(ctx, "one", pack.ID, []TreeUpdate{{Root: "/draft", Files: []TreeFile{
		{Path: "/context.txt", Mode: 0600, Body: []byte{0xff}},
	}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.PackRename(ctx, "one", pack.ID, "/draft/context.txt", "/draft/SKILL.md", false); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("invalid manifest rename = %v", err)
	}
	if err := scope.Write(ctx, "one", "/Writing/draft/SKILL.md", []byte(" \n\t"), 0600, false, false); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("blank manifest write = %v", err)
	}
	if err := scope.Write(ctx, "one", "/Writing/draft/SKILL.md", []byte("Instructions"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PackStat(ctx, "one", pack.ID, "/draft/context.txt"); err != nil {
		t.Fatal(err)
	}
}
