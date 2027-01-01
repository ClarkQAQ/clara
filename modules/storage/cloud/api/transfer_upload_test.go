package storageapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/config"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
)

func TestLegacyHeartbeatPolicy(t *testing.T) {
	previous := legacyHeartbeat
	t.Cleanup(func() { legacyHeartbeat = previous })
	ctx, root := t.Context(), t.TempDir()
	db, err := testutil.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	billingfixture.Enable(t, db, 0)
	for _, actor := range []string{"one", "two"} {
		if err = testutil.Account(ctx, db, actor, actor+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !r.URL.Query().Has("uploads") {
			t.Errorf("unexpected S3 call: %s %s", r.Method, r.URL)
		}
		io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>fixture</UploadId></InitiateMultipartUploadResult>")
	}))
	defer remote.Close()
	store, err := blob.New(ctx, db, config.Env{
		DataRoot: root, MaxFileBytes: 1 << 20, BlobBackend: "s3fs", S3UploadMode: "presigned",
		S3Endpoint: remote.URL, S3Bucket: "fixture", S3Region: "us-east-1",
		S3AccessKeyID: "fixture-key", S3SecretAccessKey: "fixture-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	api := StorageAPI{Context: &endpoint.Context{Blobs: store}}
	const confirmed = 8 << 20
	job, err := store.CreateArchive(ctx, "one", blob.ArchiveRequest{Operation: "import", Name: "test.zip", Target: "root", Size: confirmed + 8})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ArchivePart(ctx, "one", job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConfirmArchivePart(ctx, "one", job.ID, 0, "etag"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ArchivePart(ctx, "one", job.ID); err != nil {
		t.Fatal(err)
	}
	grant, err := store.BeginUpload(ctx, "one", "/test", 8)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct {
		id, path, report string
		handle           func(http.ResponseWriter, *http.Request, string)
	}{
		{job.ID, "/api/library/archives?id=" + job.ID + "&action=progress", `{"offset":8388608,"bytes":4}`, api.libraryArchives},
		{grant.ID, "/api/transfers/uploads/" + grant.ID + "/progress", `{"bytes":4}`, api.TransferUploadProgress},
	} {
		request := func(actor, body string, want int) {
			t.Helper()
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, target.path, strings.NewReader(body))
			r.SetPathValue("id", target.id)
			w := httptest.NewRecorder()
			target.handle(w, r, actor)
			if w.Code != want {
				t.Errorf("%s by %s with %q: %d %s, want %d", target.path, actor, body, w.Code, w.Body, want)
			}
		}
		legacyHeartbeat = nil
		request("one", "", http.StatusBadRequest)
		legacyHeartbeat = func(*http.Request) bool { return false }
		request("one", "", http.StatusBadRequest)
		legacyHeartbeat = func(*http.Request) bool { return true }
		request("one", target.report, http.StatusNoContent)
		request("one", "", http.StatusNoContent)
		request("two", "", http.StatusNotFound)
		for _, body := range []string{"{}", " ", "invalid"} {
			request("one", body, http.StatusBadRequest)
		}
	}
	if current, err := store.Archive(ctx, "one", job.ID); err != nil || current.Processed != confirmed {
		t.Fatalf("heartbeat changed the confirmed offset: %+v %v", current, err)
	}
	if current, err := store.UploadStatus(ctx, "one", grant.ID); err != nil || current.Progress != 4 {
		t.Fatalf("heartbeat changed upload progress: %+v %v", current, err)
	}
}
