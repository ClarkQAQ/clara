package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	runtimesettings "clara/internal/selected/settings/cloud"
	modulerpc "clara/internal/selected/sharing/cloud/rpc"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/testutil"
	"clara/internal/transport"
)

func TestInterruptedUpload(t *testing.T) {
	f := testLibrary(t, 0)
	ctx := t.Context()
	settings, err := runtimesettings.Open(ctx, f.app.Auth.DB)
	if err != nil {
		t.Fatal(err)
	}
	f.app.Auth.Settings = settings
	f.app.Blobs.UseRuntimeSettings(settings)
	values := settings.Current()
	values.Overrides.HTTPTimeout = time.Second
	values.Overrides.UploadIdleTimeout = 2 * time.Minute
	values.Revision++
	settings.PublishCommitted(values)
	handler := f.app.Handler(f.app.Auth.Config)
	job, err := f.app.Blobs.CreateArchive(ctx, "one", blob.ArchiveRequest{Operation: "import", Name: "test.zip", Target: "root", Size: 10})
	if err != nil {
		t.Fatal(err)
	}
	archive := "/api/library/archives?id=" + job.ID
	part := f.request(t, "one", "POST", archive+"&action=part", nil, 200)
	var plan blob.ArchivePartURL
	if err = json.Unmarshal(part.Body.Bytes(), &plan); err != nil || plan.IdleTimeoutMS != 120000 || plan.URL != "" {
		t.Fatalf("part %s: %v", part.Body, err)
	}
	for _, body := range []string{" ", "{}", `{"bytes":5}`} {
		f.request(t, "one", "POST", archive+"&action=progress", []byte(body), http.StatusBadRequest)
	}
	f.request(t, "one", "POST", archive+"&action=progress", []byte(`{"offset":0,"bytes":5}`), http.StatusPreconditionFailed)
	folder, err := f.app.Blobs.CreateLibraryNode(ctx, "one", "folder", "Uploads", "root")
	if err != nil {
		t.Fatal(err)
	}
	share := modulerpc.New(f.app.endpoints().rpcHost())
	invite := createTestShareLink(t, share, f, &v1.ShareTarget{EntryId: folder.ID}, blob.ShareEditor)
	acceptTestShareLink(t, share, f, invite, "two")
	const path = "/api/files?path=/interrupted.txt"
	for _, target := range []struct{ actor, route string }{
		{"one", path},
		{"two", "/api/storage/shared/" + folder.ID + "?path=/interrupted.txt"},
		{"one", "/api/transfers/conversation-upload?path=/files/4115adc6-4d3f-489a-a3fd-38de653774a0/report.txt"},
		{"one", "/api/library/instructions"},
		{"one", "/api/library/skill"},
		{"one", archive + "&offset=0"},
	} {
		for _, tc := range []struct {
			err    error
			status int
			reason string
		}{
			{io.EOF, 400, "transfer_interrupted"},
			{os.ErrDeadlineExceeded, 408, "upload_idle_timeout"},
		} {
			r := httptest.NewRequestWithContext(ctx, "PUT", target.route, io.MultiReader(strings.NewReader("{   "), iotest.ErrReader(tc.err)))
			r.ContentLength = 10
			r.Header.Set("Authorization", "Bearer "+f.token[target.actor])
			out := httptest.NewRecorder()
			transport.LimitBody(out, r, time.Second, nil)
			handler.ServeHTTP(out, r)
			if out.Code != tc.status || out.Header().Get(apperror.HTTPCodeHeader) != tc.reason {
				t.Errorf("%s: %d %s (%s)", target.route, out.Code, out.Body, out.Header())
			}
		}
	}
	f.request(t, "one", "GET", path, nil, http.StatusNotFound)
	f.request(t, "one", "GET", "/api/files?path=/Uploads/interrupted.txt", nil, http.StatusNotFound)
	if current, err := f.app.Blobs.Archive(ctx, "one", job.ID); err != nil || current.Processed != 0 || current.State != "uploading" {
		t.Fatalf("short part advanced job: %+v %v", current, err)
	}
}

func TestSkillUploadDeadline(t *testing.T) {
	f := testLibrary(t, 0)
	handler := f.app.Handler(f.app.Auth.Config)
	const ordinary = time.Second
	upload := f.app.Auth.Settings.Limits().UploadIdleTimeout
	request := func(method, route, body string, status int, want time.Duration) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, route, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+f.token["one"])
		w := httptest.NewRecorder()
		var got time.Duration
		transport.LimitBody(w, r, ordinary, func(_ *http.Request, d time.Duration) time.Duration { got = d; return d })
		handler.ServeHTTP(w, r)
		if got != want || w.Code != status {
			t.Fatalf("%s %s got %d (%s), limit %v want %v", method, route, w.Code, w.Body, got, want)
		}
		return w
	}
	const path = "/api/library/skill"
	out := request("POST", path+"?parentId=root", `{"name":"Example"}`, http.StatusCreated, ordinary)
	var entry blob.LibraryEntry
	if err := json.Unmarshal(out.Body.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	target := path + "?id=" + entry.ID
	skill, err := f.app.Blobs.GetLibrarySkill(t.Context(), "one", entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	invalid := request("PUT", target, `{"revision":`, http.StatusBadRequest, upload)
	if code := invalid.Header().Get(apperror.HTTPCodeHeader); code != "resource_invalid" {
		t.Fatal("invalid JSON was reported as a failed transfer", code)
	}
	payload := `{"revision":"` + skill.Revision + `","changes":[{"path":"notes.txt","text":"lesson"}]}`
	request("PUT", target, payload, http.StatusOK, upload)
	if got := f.request(t, "one", "GET", path+"/file?id="+entry.ID+"&path=notes.txt", nil, 200).Body.String(); got != "lesson" {
		t.Fatalf("saved %q", got)
	}
}

func TestUnknownLengthUploadFailure(t *testing.T) {
	f := testLibrary(t, 0)
	handler := f.app.Handler(f.app.Auth.Config)
	const path = "/api/files?path=/prefix.txt"
	for _, tc := range []struct {
		size   int64
		err    error
		status int
		reason string
	}{
		{4, io.ErrUnexpectedEOF, 400, "transfer_interrupted"},
		{512, os.ErrDeadlineExceeded, 408, "upload_idle_timeout"},
	} {
		// A read failure inside or exactly at the MIME prefix must abort publication.
		data := strings.NewReader(strings.Repeat("x", int(tc.size)))
		end := iotest.DataErrReader(io.MultiReader(data, iotest.ErrReader(tc.err)))
		r := httptest.NewRequestWithContext(t.Context(), "PUT", path, io.LimitReader(end, tc.size))
		r.ContentLength = -1
		r.Header.Set("Authorization", "Bearer "+f.token["one"])
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, r)
		if out.Code != tc.status || out.Header().Get(apperror.HTTPCodeHeader) != tc.reason {
			t.Fatalf("prefix %d: %d %s", tc.size, out.Code, out.Body)
		}
		f.request(t, "one", "GET", path, nil, http.StatusNotFound)
	}
	// Retry over HTTP with a clean, chunked body shorter than the MIME prefix.
	server := httptest.NewServer(handler)
	defer server.Close()
	r, err := http.NewRequestWithContext(t.Context(), "PUT", server.URL+path, strings.NewReader("part"))
	if err != nil {
		t.Fatal(err)
	}
	r.ContentLength = -1
	r.Header.Set("Authorization", "Bearer "+f.token["one"])
	res, err := server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatal("clean upload", res.Status)
	}
	if got := f.request(t, "one", "GET", path, nil, 200).Body.String(); got != "part" {
		t.Fatalf("saved %q", got)
	}
}

func TestInterruptedBackupUpload(t *testing.T) {
	db, err := testutil.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app, handler := setupBackupServer(t, db, 3)
	_, token := registerBackupAccount(t, app, "admin@upload.test")
	for _, action := range []string{"preview", "import"} {
		part := strings.NewReader("--test\r\nContent-Disposition: form-data; name=\"file\"; filename=\"backup.json\"\r\n\r\n{")
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/api/admin/backup/"+action, io.MultiReader(part, iotest.ErrReader(os.ErrDeadlineExceeded)))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "multipart/form-data; boundary=test")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 408 || w.Header().Get(apperror.HTTPCodeHeader) != "upload_idle_timeout" {
			t.Errorf("%s: %d %s", action, w.Code, w.Body)
		}
	}
}
