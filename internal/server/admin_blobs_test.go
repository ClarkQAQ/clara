package server

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/auditentry"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	knowledge "clara/internal/selected/knowledge/cloud"
	blob "clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

func blobFixture(t *testing.T, db *store.Store) libraryFixture {
	f := newLibraryFixture(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db, 0)
	t.Cleanup(f.app.Blobs.Close)
	f.app.Knowledge = knowledge.New(db, f.app.Blobs)
	db.Account.UpdateOneID("one").SetAdmin(true).ExecX(t.Context())
	return f
}

func TestAdminBlobLifecycle(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := blobFixture(t, db)
		s, admin, user := f.app, f.token["one"], f.token["two"]
		write := func(owner, name, data string) string {
			t.Helper()
			if err := s.Blobs.Write(ctx, owner, name, []byte(data), 0600, true, true); err != nil {
				t.Fatal(err)
			}
			key, err := s.Blobs.Revision(ctx, owner, name)
			if err != nil {
				t.Fatal(err)
			}
			return key
		}
		key := write("two", "/docs/page.md", "# subject")
		other := write("two", "/docs/keep.txt", "keep")
		orphan := write("one", "/obsolete", "old")
		write("one", "/obsolete", "new")
		_, err := s.endpoints().AdminListBlobs(ctx, preferenceRequest(&v1.AdminListBlobsRequest{}, user))
		requireErrorDetail(t, err, "admin_required")
		_, err = s.endpoints().AdminListBlobReferences(ctx, preferenceRequest(&v1.AdminListBlobReferencesRequest{Digest: key}, user))
		requireErrorDetail(t, err, "admin_required")
		_, err = s.endpoints().AdminCreateBlobDownload(ctx, preferenceRequest(&v1.AdminCreateBlobDownloadRequest{Digest: key}, user))
		requireErrorDetail(t, err, "admin_required")
		_, err = s.endpoints().AdminPreviewBlobDeletion(ctx, preferenceRequest(&v1.AdminPreviewBlobDeletionRequest{}, user))
		requireErrorDetail(t, err, "admin_required")
		_, err = s.endpoints().AdminDeleteBlobs(ctx, preferenceRequest(&v1.AdminDeleteBlobsRequest{}, user))
		requireErrorDetail(t, err, "admin_required")
		image := write("two", "/image.bin", "\x89PNG\r\n\x1a\n")
		empty := write("two", "/empty.TXT", "")
		for _, want := range []struct{ digest, name, media string }{
			{key, "page.md", "text/markdown"},
			{orphan, "", "text/plain"},
			{image, "image.bin", "image/png"},
			{empty, "empty.TXT", "text/plain"},
		} {
			list, err := s.endpoints().AdminListBlobs(ctx, preferenceRequest(&v1.AdminListBlobsRequest{DigestPrefix: want.digest[:10]}, admin))
			if err != nil || len(list.Msg.Blobs) != 1 || list.Msg.Blobs[0].Name != want.name || list.Msg.Blobs[0].MimeType != want.media {
				t.Fatalf("list %q: %v %v", want.name, list, err)
			}
		}
		grant, err := s.endpoints().AdminCreateBlobDownload(ctx, preferenceRequest(&v1.AdminCreateBlobDownloadRequest{Digest: key, Preview: true}, admin))
		if err != nil || grant.Msg.ContentType != "text/markdown" {
			t.Fatalf("grant %v %v", grant, err)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, grant.Msg.Url, nil)
		req.Header.Set("Range", "bytes=2-4")
		rec := httptest.NewRecorder()
		s.Handler(s.Auth.Config).ServeHTTP(rec, req)
		if rec.Code != 206 || rec.Body.String() != "sub" {
			t.Fatalf("preview range: %v %q", rec.Code, rec.Body.String())
		}
		download, err := s.endpoints().AdminCreateBlobDownload(ctx, preferenceRequest(&v1.AdminCreateBlobDownloadRequest{Digest: orphan}, admin))
		if err != nil {
			t.Fatal(err)
		}
		if got := f.request(t, "", http.MethodGet, download.Msg.Url, nil, 200).Body.String(); got != "old" {
			t.Fatal(got)
		}
		digests := []string{key, orphan, key}
		check := func() *v1.AdminPreviewBlobDeletionResponse {
			t.Helper()
			value, err := s.endpoints().AdminPreviewBlobDeletion(ctx, preferenceRequest(&v1.AdminPreviewBlobDeletionRequest{Digests: digests}, admin))
			if err != nil {
				t.Fatal(err)
			}
			return value.Msg
		}
		remove := func(revision string, confirmed bool) error {
			t.Helper()
			out, err := s.endpoints().AdminDeleteBlobs(ctx, preferenceRequest(&v1.AdminDeleteBlobsRequest{Digests: digests, Revision: revision, ConfirmReferences: confirmed}, admin))
			if err == nil && (len(out.Msg.FailedDigests) != 0 || len(out.Msg.ReusedDigests) != 0) {
				t.Fatal(out.Msg)
			}
			return err
		}
		first := check()
		if first.Objects != 2 || first.References != 1 || first.Accounts != 1 || connect.CodeOf(remove(first.Revision, false)) != connect.CodeAborted {
			t.Fatalf("impact: %v", first)
		}
		write("one", "/copy", "# subject")
		if err := s.Blobs.Remove(ctx, "two", "/docs", true); err != nil {
			t.Fatal(err)
		}
		if err := remove(first.Revision, true); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale impact: %v", err)
		}
		refs, err := s.endpoints().AdminListBlobReferences(ctx, preferenceRequest(&v1.AdminListBlobReferencesRequest{Digest: key}, admin))
		if err != nil || len(refs.Msg.References) != 2 || refs.Msg.References[1].Account.Id != "two" || !refs.Msg.References[1].Trashed {
			t.Fatalf("holders %v %v", refs, err)
		}
		if err := remove(check().Revision, true); err != nil {
			t.Fatal(err)
		}
		f.request(t, "", http.MethodGet, grant.Msg.Url, nil, 404)
		for _, k := range digests {
			if _, err := db.Blob.Get(ctx, k); !ent.IsNotFound(err) {
				t.Fatalf("object remains: %v", err)
			}
		}
		if _, err := db.Blob.Get(ctx, other); err != nil {
			t.Fatal(err)
		}
		item := db.TrashItem.Query().OnlyX(ctx)
		if item.Size != 4 {
			t.Fatalf("trash bytes %d", item.Size)
		}
		if err := s.Blobs.RestoreTrash(ctx, "two", item.ID); err != nil {
			t.Fatal(err)
		}
		if body, err := s.Blobs.Read(ctx, "two", "/docs/keep.txt"); err != nil || string(body) != "keep" {
			t.Fatalf("sibling %q %v", body, err)
		}
		if _, err := s.Blobs.Read(ctx, "two", "/docs/page.md"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if db.AuditEntry.Query().Where(auditentry.ActionEQ("blob.delete")).CountX(ctx) != 1 {
			t.Fatal("missing audit")
		}
	})
}

func TestAdminBlobWikiAndSkills(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := blobFixture(t, db)
		s, wiki, store := f.app, f.app.Knowledge, f.app.Blobs
		space, err := store.CreateLibraryNode(ctx, "two", "folder", "Test", "root")
		if err != nil {
			t.Fatal(err)
		}
		page, err := wiki.CreatePage(ctx, "two", knowledge.CreatePageInput{ParentID: space.ID, Title: "Delete", Markdown: "removed"})
		if err != nil {
			t.Fatal(err)
		}
		survivor, err := wiki.CreatePage(ctx, "two", knowledge.CreatePageInput{ParentID: space.ID, Title: "Keep", Markdown: "retained"})
		if err != nil {
			t.Fatal(err)
		}
		if err = store.Write(ctx, "two", "/Test/two.txt", []byte("remove me"), 0600, false, false); err != nil {
			t.Fatal(err)
		}
		pack := space
		recycled, err := store.CreateLibraryNode(ctx, "two", "folder", "Archived", "root")
		if err != nil {
			t.Fatal(err)
		}
		for _, dir := range []blob.LibraryEntry{pack, recycled} {
			if _, err = store.CreateSkill(ctx, "two", dir.ID, "example", []byte("---\ntype: skill\ntitle: example\n---\nskill")); err != nil {
				t.Fatal(err)
			}
			if err = store.Write(ctx, "two", dir.Path+"/example/helper", []byte("extra"), 0644, true, false); err != nil {
				t.Fatal(err)
			}
			if _, err = store.CreateSkill(ctx, "two", dir.ID, "other", []byte("---\ntype: skill\ntitle: other\n---\nsibling")); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.RemoveLibraryNode(ctx, "two", recycled.ID); err != nil {
			t.Fatal(err)
		}
		key := func(kind blob.Scope, name string) string {
			t.Helper()
			digest, err := store.Scope(kind).Revision(ctx, "two", name)
			if err != nil {
				t.Fatal(err)
			}
			return digest
		}
		keys := []string{key(blob.Space, "/Test/Delete.md"),
			key(blob.Space, "/Test/two.txt"), key(blob.Space, "/Test/example/SKILL.md")}
		if err := store.RemoveLibraryNode(ctx, "two", page.ID); err != nil {
			t.Fatal(err)
		}
		for i, digest := range keys[:2] {
			refs, _, err := store.AdminReferences(ctx, digest, "")
			if err != nil || len(refs) != 1 || refs[0].Trashed != (i == 0) {
				t.Fatalf("wiki references: %+v %v", refs, err)
			}
		}
		impact, err := store.PreviewDeletion(ctx, keys)
		if err != nil || impact.Skills != 2 || impact.Pages != 1 || impact.AdditionalFiles != 2 {
			t.Fatalf("impact %+v %v", impact, err)
		}
		out, err := s.endpoints().AdminDeleteBlobs(ctx, preferenceRequest(&v1.AdminDeleteBlobsRequest{Digests: keys, Revision: impact.Revision, ConfirmReferences: true}, f.token["one"]))
		if err != nil || len(out.Msg.FailedDigests)+len(out.Msg.ReusedDigests) != 0 {
			t.Fatalf("delete %v %v", out, err)
		}
		if _, err := wiki.GetPage(ctx, "two", survivor.ID); err != nil {
			t.Fatal(err)
		}
		item := db.TrashItem.Query().OnlyX(ctx)
		if item.Size != int64(len("---\ntype: skill\ntitle: other\n---\nsibling")) {
			t.Fatalf("recycled pack size: %d", item.Size)
		}
		if err := store.RestoreTrash(ctx, "two", item.ID); err != nil {
			t.Fatal(err)
		}
		for _, current := range []blob.LibraryEntry{pack, recycled} {
			if _, err := store.Scope(blob.Space).Stat(ctx, "two", "/"+current.Name+"/example"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("skill remains")
			}
			if body, err := store.Read(ctx, "two", current.Path+"/other/SKILL.md"); err != nil || string(body) != "---\ntype: skill\ntitle: other\n---\nsibling" {
				t.Fatalf("sibling %q %v", body, err)
			}
		}
	})
}
