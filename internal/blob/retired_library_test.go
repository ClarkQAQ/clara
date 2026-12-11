package blob

import (
	"context"
	"crypto/sha512"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"testing"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/assetchange"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/specialfile"
	"clara/internal/db/ent/storagechange"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/storageterm"
	"clara/internal/db/ent/trashitem"
)

func TestPurgeRetiredStandaloneAssets(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		t.Setenv("TEST_POSTGRES_DSN", "")
		checkPurgeRetiredStandaloneAssets(t)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		if os.Getenv("TEST_POSTGRES_DSN") == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		checkPurgeRetiredStandaloneAssets(t)
	})
}

func checkPurgeRetiredStandaloneAssets(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const body = "shared contents"
	pack, err := store.CreatePack(ctx, "one", SkillPacks, "Writing")
	check(err)
	packID, err := ResolveFileID(ctx, db.Client, pack.ID)
	check(err)
	const manifest = "/guide/SKILL.md"
	check(store.Scope(SkillPacks).Write(ctx, "one", "/Writing"+manifest, []byte(body), 0600, true, false))
	link := createTestShareLink(t, ctx, store, pack.ID, ShareViewer)
	acceptTestShareLink(t, ctx, store, link)
	packActivity := db.StorageChange.Query().Where(storagechange.ScopeEQ(shareActivity), storagechange.NodeIDEQ(packID))
	packActivityCount, err := packActivity.Clone().Count(ctx)
	check(err)
	check(db.Conversation.Create().SetID("chat").SetAccountID("one").SetTitle("Earlier chat").SetKind(conversation.KindOrdinary).SetUpdatedAt(1).Exec(ctx))
	const historicalAttachment = "/mnt/conversation/generated/sticker.gif"
	check(store.WriteConversationFile(ctx, "one", "chat", "Earlier chat", historicalAttachment, []byte(body), nil))
	check(store.Write(ctx, "one", "/ordinary/SKILL.md", []byte(body), 0600, true, false))
	check(store.Write(ctx, "one", "/ordinary-trash.txt", []byte(body), 0600, false, false))
	check(store.Remove(ctx, "one", "/ordinary-trash.txt", false))
	sharedDigest, err := store.Revision(ctx, "one", "/ordinary/SKILL.md")
	check(err)
	seedBlob := func(text string) string {
		data := []byte(text)
		digest := fmt.Sprintf("%x", sha512.Sum512(data))
		check(store.backend.put(ctx, digest, data))
		check(db.Blob.Create().SetID(digest).SetChecksum(int64(crc32.ChecksumIEEE(data))).SetSize(int64(len(data))).SetTouchedAt(1).Exec(ctx))
		return digest
	}
	sticker := seedBlob("personal sticker")
	snapshot := seedBlob("single skill share snapshot")
	prerelease := seedBlob("prerelease standalone resource")
	trashBlob := seedBlob("obsolete trash")
	oldSkill, err := db.File.Create().SetAccountID("one").SetKind("skills").SetPath([]byte("/guide")).
		SetMode(int64(fs.ModeDir | 0755)).SetModifiedAt(1).Save(ctx)
	check(err)
	for _, value := range []struct{ kind, name, digest string }{
		{"skills", manifest, sharedDigest},
		{"stickers", "/sticker.gif", sticker},
		{"shared_skill_snapshot", fmt.Sprintf("/%d/version/SKILL.md", oldSkill.ID), snapshot},
	} {
		check(db.File.Create().SetAccountID("one").SetKind(value.kind).SetPath([]byte(value.name)).
			SetDigest(value.digest).SetMode(0600).SetModifiedAt(1).Exec(ctx))
	}
	check(db.SpecialFile.Create().SetID(packID).SetAccountID("one").SetKind("skills").SetPath([]byte("/guide/SKILL.md")).
		SetDigest(prerelease).SetMode(0600).SetModifiedAt(1).Exec(ctx))
	check(db.SpecialFile.Create().SetID(packID + 1000).SetAccountID("one").SetKind("instructions").SetPath([]byte(InstructionsPath)).
		SetDigest(sharedDigest).SetMode(0600).SetModifiedAt(1).Exec(ctx))
	check(db.StorageTerm.Create().SetNodeID(oldSkill.ID).SetTerm("guide").SetWeight(1).Exec(ctx))
	check(db.StorageGrant.Create().SetNodeID(oldSkill.ID).SetOwnerID("one").SetAccountID("two").SetRole(ShareViewer).SetCreatedAt(1).Exec(ctx))
	check(db.StorageGrant.Create().SetNodeID(10000).SetOwnerID("one").SetAccountID("two").SetRole(ShareViewer).SetSkillVersion("version").SetCreatedAt(1).Exec(ctx))
	check(db.TrashItem.Create().SetID("retired-trash").SetAccountID("one").SetKind("stickers").SetPath("/old.gif").
		SetDirectory(false).SetSize(1).SetDeletedAt(1).SetExpiresAt(time.Now().Add(time.Hour).UnixMilli()).Exec(ctx))
	check(db.TrashFile.Create().SetItemID("retired-trash").SetPath([]byte("/old.gif")).SetNodeID(10001).
		SetDigest(trashBlob).SetMode(0600).SetModifiedAt(1).Exec(ctx))
	check(db.StorageGrant.Create().SetNodeID(10001).SetOwnerID("one").SetAccountID("two").SetRole(ShareViewer).SetCreatedAt(1).Exec(ctx))
	for _, event := range []struct {
		scope string
		id    int64
	}{
		{"skills", oldSkill.ID},
		{shareActivity, oldSkill.ID},
		{shareActivity, 10001},
	} {
		check(db.StorageChange.Create().SetAccountID("two").SetScope(event.scope).SetOperation("change").
			SetNodeID(event.id).SetPath([]byte("/guide")).SetCreatedAt(1).Exec(ctx))
	}
	check(db.AssetChange.Create().SetOwnerID("one").SetResourceID(oldSkill.ID).SetKind("skills").SetActorID("one").
		SetActorName("one").SetOperation("create").SetPaths([]string{"/guide"}).SetPreviousPaths([]string{}).SetCreatedAt(1).Exec(ctx))

	aborted := errors.New("interrupted purge")
	block := true
	db.SpecialFile.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			if block && mutation.Op() == ent.OpDelete {
				return nil, aborted
			}
			return next.Mutate(ctx, mutation)
		})
	})
	if err := store.PurgeRetiredStandaloneAssets(ctx); !errors.Is(err, aborted) {
		t.Fatalf("interrupted purge = %v", err)
	}
	if row, err := db.Blob.Get(ctx, sticker); err != nil || row.TouchedAt != 1 {
		t.Fatalf("interrupted purge changed the blob grace period: %v %v", row, err)
	}
	_, err = db.File.Get(ctx, oldSkill.ID)
	check(err)
	block = false
	before := time.Now()
	check(store.PurgeRetiredStandaloneAssets(ctx))
	check(store.PurgeRetiredStandaloneAssets(ctx))

	expectCount := func(name string, want int, query func(context.Context) (int, error)) {
		t.Helper()
		if count, err := query(ctx); err != nil || count != want {
			t.Fatalf("%s count = %d, %v, want %d", name, count, err, want)
		}
	}
	kinds := []string{"skills", "stickers", "shared_skill_snapshot"}
	expectCount("retired files", 0, db.File.Query().Where(file.KindIn(kinds...)).Count)
	expectCount("prerelease files", 0, db.SpecialFile.Query().Where(specialfile.KindIn(kinds...)).Count)
	expectCount("unrelated prerelease file", 1, db.SpecialFile.Query().Where(specialfile.KindEQ("instructions")).Count)
	expectCount("retired search terms", 0, db.StorageTerm.Query().Where(storageterm.NodeIDEQ(oldSkill.ID)).Count)
	expectCount("retired events", 0, db.StorageChange.Query().Where(storagechange.Or(
		storagechange.ScopeIn(kinds...), storagechange.NodeIDIn(oldSkill.ID, 10001))).Count)
	expectCount("retired asset changes", 0, db.AssetChange.Query().Where(assetchange.KindIn(kinds...)).Count)
	expectCount("pack share activity", packActivityCount, packActivity.Count)
	expectCount("pack grant", 1, db.StorageGrant.Query().Where(storagegrant.NodeIDEQ(packID)).Count)
	expectCount("all grants", 1, db.StorageGrant.Query().Count)
	expectCount("ordinary trash", 1, db.TrashItem.Query().Where(trashitem.KindEQ(string(Space))).Count)
	expectCount("retired trash", 0, db.TrashItem.Query().Where(trashitem.KindIn(kinds...)).Count)
	check(store.CleanUnreferenced(ctx, before.Add(-time.Second)))
	_, err = db.Blob.Get(ctx, sticker)
	check(err)
	check(store.CleanUnreferenced(ctx, time.Now().Add(time.Second)))
	for _, digest := range []string{sticker, snapshot, prerelease, trashBlob} {
		if _, err := db.Blob.Get(ctx, digest); !ent.IsNotFound(err) {
			t.Fatalf("retired blob metadata retained: %v", err)
		}
		if _, err := store.backend.read(ctx, digest, 1); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("retired blob content retained: %v", err)
		}
	}
	if data, _, err := store.PackReadVersion(ctx, "two", pack.ID, manifest); err != nil || string(data) != body {
		t.Fatalf("shared pack contents = %q, %v", data, err)
	}
	if history, err := store.PackHistory(ctx, "two", pack.ID, 0, 10); err != nil || len(history) == 0 {
		t.Fatalf("pack history = %+v, %v", history, err)
	}
	if data, err := store.Scope(ConversationFiles).Read(ctx, "one", historicalAttachment); err != nil || string(data) != body {
		t.Fatalf("historical attachment = %q, %v", data, err)
	}
}
