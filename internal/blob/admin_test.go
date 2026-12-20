package blob

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/audit"
	"clara/internal/db/ent"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/file"
)

func TestAdminBlobList(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	body := []byte("same")
	if err := store.Write(ctx, "one", "/x.txt", body, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	key, _ := store.Revision(ctx, "one", "/x.txt")
	initial := db.Blob.GetX(ctx, key).CreatedAt
	if initial == 0 {
		t.Fatal("creation not recorded")
	}
	db.Blob.UpdateOneID(key).SetTouchedAt(1).ExecX(ctx)
	if err := store.Write(ctx, "two", "/y.txt", body, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Remove(ctx, "two", "/y.txt", false); err != nil {
		t.Fatal(err)
	}
	db.File.Create().SetNamespace("instructions").SetAccountID("one").SetPath([]byte("/AGENTS.md")).SetDigest(key).SetMode(0600).SetModifiedAt(1).ExecX(ctx)
	used := true
	rows, next, err := store.AdminList(ctx, AdminFilter{Sort: storedblob.FieldTouchedAt, Referenced: &used, Prefix: strings.ToUpper(key[:8])})
	if err != nil || next != "" || len(rows) != 1 || rows[0].Accounts != 2 || rows[0].References != 3 || rows[0].CreatedAt != initial || rows[0].TouchedAt < initial || rows[0].Name != "x.txt" {
		t.Fatalf("list: %+v %q %v", rows, next, err)
	}
	refs, next, err := store.AdminReferences(ctx, key, "")
	if err != nil || len(refs) != 3 || refs[0].Total != 2 || refs[1].Source != 0 || refs[2].Source != 2 || refs[2].AccountID != "two" || next != "" {
		t.Fatalf("refs: %+v %v", refs, err)
	}
	content, err := store.AdminContent(ctx, key, "")
	if err != nil || content.Path != "x.txt" {
		t.Fatalf("download: %+v %v", content, err)
	}
	used = false
	if rows, _, err = store.AdminList(ctx, AdminFilter{Sort: storedblob.FieldSize, Referenced: &used}); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected orphan: %+v %v", rows, err)
	}
	var copies []*ent.FileCreate
	for i := range adminPageSize {
		copies = append(copies, db.File.Create().SetAccountID("one").SetPath([]byte(fmt.Sprintf("/copy-%d", i))).SetDigest(key).SetMode(0600).SetModifiedAt(1))
	}
	db.File.CreateBulk(copies...).ExecX(ctx)
	refs, next, err = store.AdminReferences(ctx, key, "")
	if err != nil || len(refs) != adminPageSize || refs[0].Total != adminPageSize+2 || next == "" {
		t.Fatalf("first reference page: %d %q %v", len(refs), next, err)
	}
	tail, next, err := store.AdminReferences(ctx, key, next)
	if err != nil || len(tail) != 3 || tail[0].ID <= refs[len(refs)-1].ID || tail[0].Total != adminPageSize+2 || tail[1].Source != 0 || tail[2].AccountID != "two" || next != "" {
		t.Fatalf("last reference page: %+v %q %v", tail, next, err)
	}
}

func TestAdminBlobOrder(t *testing.T) {
	store, db := newTestLibrary(t)
	ctx := t.Context()
	var builders []*ent.BlobCreate
	for i := range 127 {
		builders = append(builders, db.Blob.Create().SetID(fmt.Sprintf("%0128x", i)).SetSize(int64(i%3)).SetChecksum(0).SetCreatedAt(int64(i%2)).SetTouchedAt(int64(i%7)))
	}
	db.Blob.CreateBulk(builders...).ExecX(ctx)
	for field, read := range map[string]func(AdminObject) int64{
		storedblob.FieldSize:      func(r AdminObject) int64 { return r.Size },
		storedblob.FieldCreatedAt: func(r AdminObject) int64 { return r.CreatedAt },
		storedblob.FieldTouchedAt: func(r AdminObject) int64 { return r.TouchedAt },
	} {
		for _, asc := range []bool{true, false} {
			f := AdminFilter{Sort: field, Ascending: asc}
			seen := map[string]bool{}
			var previous AdminObject
			for {
				rows, next, err := store.AdminList(ctx, f)
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range rows {
					a, b := read(previous), read(r)
					if field == storedblob.FieldCreatedAt && asc {
						if a == 0 {
							a = 2
						}
						if b == 0 {
							b = 2
						}
					}
					if seen[r.Digest] || len(seen) > 0 && (asc && a > b || !asc && a < b) {
						t.Fatalf("bad order %s asc=%v %d -> %d", field, asc, a, b)
					}
					previous = r
					seen[r.Digest] = true
				}
				if next == "" {
					break
				}
				f.Cursor = next
			}
			if len(seen) != len(builders) {
				t.Fatalf("got %d objects", len(seen))
			}
		}
	}
}

func TestAdminBlobRollbackAndReuse(t *testing.T) {
	store, db := testLibrary(t, 0)
	ctx := t.Context()
	body := []byte("shared")
	if err := store.Write(ctx, "one", "/original", body, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	key, err := store.Revision(ctx, "one", "/original")
	if err != nil {
		t.Fatal(err)
	}
	db.File.Create().SetNamespace("instructions").SetAccountID("one").SetPath([]byte("/AGENTS.md")).SetDigest(key).SetMode(0600).SetModifiedAt(1).ExecX(ctx)
	keys := []string{key}
	entry, err := store.Stat(ctx, "one", "/original")
	if err != nil {
		t.Fatal(err)
	}
	link := createTestShareLink(t, ctx, store, entry.ID, ShareViewer)
	acceptTestShareLink(t, ctx, store, link)
	if err := store.SetLibraryFavorite(ctx, "one", entry.ID, true); err != nil {
		t.Fatal(err)
	}
	chat := db.Conversation.Create().SetID("chat").SetAccountID("one").SetKind(conversation.KindOrdinary).SetTitle("chat").SetUpdatedAt(1).SaveX(ctx)
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		_, err := store.ReferenceChatFile(ctx, tx, chat, Space, "/original", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	plan, err := store.PreviewDeletion(ctx, keys)
	if err != nil || plan.References != 2 || plan.Accounts != 1 {
		t.Fatalf("impact %+v %v", plan, err)
	}
	abort := errors.New("audit unavailable")
	fail := true
	auditing := make(chan struct{})
	db.AuditEntry.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if fail {
				return nil, abort
			}
			close(auditing)
			return next.Mutate(ctx, m)
		})
	})
	remove := func() (DeletionResult, error) {
		return store.DeleteObjects(ctx, audit.Actor{Identity: "one"}, keys, plan.Revision, true)
	}
	if _, err := remove(); !errors.Is(err, abort) {
		t.Fatalf("unexpected error: %v", err)
	}
	if data, err := store.Read(ctx, "one", "/original"); err != nil || string(data) != "shared" || db.File.Query().Where(file.NamespaceEQ("instructions")).CountX(ctx) != 1 {
		t.Fatalf("rollback lost a reference: %q %v", data, err)
	}
	// Hold collection until a second account has reused the object after commit.
	fail = false
	store.mu.Lock()
	done := make(chan struct{})
	var result DeletionResult
	go func() {
		defer close(done)
		result, err = remove()
	}()
	select {
	case <-done:
		store.mu.Unlock()
		t.Fatalf("deletion stopped before audit: %v", err)
	case <-auditing:
	}
	writeErr := store.Write(ctx, "two", "/new", body, 0600, false, false)
	store.mu.Unlock()
	<-done
	if err != nil || writeErr != nil || !slices.Equal(result.Reused, keys) || len(result.Failed) != 0 || db.File.Query().Where(file.NamespaceEQ("instructions")).ExistX(ctx) {
		t.Fatalf("reuse: %+v %v %v", result, err, writeErr)
	}
	if data, err := store.Read(ctx, "two", "/new"); err != nil || string(data) != "shared" {
		t.Fatalf("reused content: %q %v", data, err)
	}
	if db.ShareLink.Query().ExistX(ctx) || db.StorageGrant.Query().ExistX(ctx) || db.LibraryBookmark.Query().ExistX(ctx) || db.ConversationFileReference.Query().ExistX(ctx) {
		t.Fatal("stale node references")
	}
}

func TestAdminBlobS3Retry(t *testing.T) {
	ctx := t.Context()
	fixture := newS3TransferFixture(t)
	var fail atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && fail.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fixture.serve(w, r)
	}))
	t.Cleanup(proxy.Close)
	store := openS3TransferStore(t, s3TestConfig(proxy.URL))
	t.Cleanup(store.Close)
	if err := store.Write(ctx, "one", "/remote", []byte("remote"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	key, err := store.Revision(ctx, "one", "/remote")
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{key}
	remove := func(refs int64) DeletionResult {
		t.Helper()
		plan, err := store.PreviewDeletion(ctx, keys)
		if err != nil || plan.References != refs {
			t.Fatalf("impact: %+v %v", plan, err)
		}
		result, err := store.DeleteObjects(ctx, audit.Actor{Identity: "one"}, keys, plan.Revision, refs > 0)
		if err != nil || len(result.Reused) != 0 {
			t.Fatalf("delete: %+v %v", result, err)
		}
		return result
	}
	fail.Store(true)
	if result := remove(1); !slices.Equal(result.Failed, keys) {
		t.Fatalf("missing retry: %+v", result)
	}
	content, err := store.AdminContent(ctx, key, "")
	if err != nil || content.Path != key {
		t.Fatalf("orphan: %+v %v", content, err)
	}
	if data, err := store.ReadDownload(ctx, content); err != nil || string(data) != "remote" {
		t.Fatalf("read: %q %v", data, err)
	}
	fail.Store(false)
	if result := remove(0); len(result.Failed) != 0 {
		t.Fatalf("retry: %+v", result)
	}
	if _, err := store.AdminContent(ctx, key, ""); !ent.IsNotFound(err) {
		t.Fatalf("object remains: %v", err)
	}
}
