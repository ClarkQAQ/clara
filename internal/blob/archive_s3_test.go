package blob

import (
	"archive/zip"
	"bytes"
	ent "clara/ent/cloud"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestArchiveS3CompletionRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		queueFailure, interrupted, uploaded bool
		lostResponse, wrongSize             bool
	}{
		{name: "queue failure", queueFailure: true},
		{name: "before completion", interrupted: true},
		{name: "after completion", interrupted: true, uploaded: true},
		{name: "lost response", lostResponse: true},
		{name: "wrong size", interrupted: true, uploaded: true, wrongSize: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			raw := zipFixture(t, 1)
			var completed atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "POST":
					if r.URL.Query().Get("uploadId") != "upload" || completed.Swap(true) {
						t.Error("unexpected multipart creation or repeated completion")
					}
					if !tc.lostResponse {
						fmt.Fprint(w, "<CompleteMultipartUploadResult/>")
					}
				case "HEAD", "GET":
					if !completed.Load() {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					body := raw
					if tc.wrongSize {
						body = raw[:len(raw)-1]
					}
					w.Header().Set("Content-Length", fmt.Sprint(len(body)))
					if r.Method == "GET" {
						w.Write(body)
					}
				case "DELETE":
					w.WriteHeader(http.StatusNotFound)
					fmt.Fprint(w, "<Error><Code>NoSuchUpload</Code></Error>")
				default:
					t.Errorf("unexpected %s", r.Method)
				}
			}))
			defer server.Close()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			_, db := testLibrary(t, 0)
			cfg := s3TestConfig(server.URL)
			cfg.DataRoot, cfg.S3UploadMode = t.TempDir(), "presigned"
			store, err := New(ctx, db, cfg)
			check(err)
			defer store.Close()
			job, err := store.CreateArchive(ctx, "one", ArchiveRequest{Operation: "import", Target: "root", Name: "cloud.zip", Size: int64(len(raw))})
			check(err)
			check(store.saveParts(job.ID, archiveUpload{ID: "upload"}))
			if tc.queueFailure {
				injected := errors.New("queue failed")
				fail := true
				db.ArchiveJob.Use(func(next ent.Mutator) ent.Mutator {
					return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
						if fail && m.Op() == ent.OpUpdateOne {
							return nil, injected
						}
						return next.Mutate(ctx, m)
					})
				})
				if _, err := store.ConfirmArchivePart(ctx, "one", job.ID, 0, "tag"); !errors.Is(err, injected) {
					t.Fatalf("expected queue failure, got %v", err)
				}
				fail = false
				part, err := store.ArchivePart(ctx, "one", job.ID)
				check(err)
				if !strings.Contains(part.URL, "uploadId=upload") {
					t.Fatalf("lost upload ID: %s", part.URL)
				}
			}
			job, err = store.ConfirmArchivePart(ctx, "one", job.ID, 0, "tag")
			check(err)
			if job.State != "queued" || completed.Load() {
				t.Fatalf("remote completion before queue commit: %v", job.State)
			}
			if tc.interrupted {
				state, err := store.loadParts(job.ID)
				check(err)
				state.Completing = true
				check(store.saveParts(job.ID, state))
				completed.Store(tc.uploaded)
			}
			task := archiveTask{Store: store, job: job, dir: store.archiveDir(job.ID)}
			f, err := task.sourceZIP(ctx, LibraryEntry{})
			if tc.wrongSize {
				if !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("accepted wrong object size: %v", err)
				}
				check(store.abortParts(ctx, store.backend.(objectStore), job.ID))
				return
			}
			check(err)
			defer f.Close()
			data, err := io.ReadAll(f)
			check(err)
			if !bytes.Equal(data, raw) {
				t.Fatal("recovered ZIP differs from upload")
			}
			if _, err := store.loadParts(job.ID); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("stale multipart state: %v", err)
			}
		})
	}
}

func TestArchiveS3(t *testing.T) {
	var lock sync.Mutex
	objects := map[string][]byte{}
	parts := map[string][]byte{}
	reject := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		defer lock.Unlock()
		key, q := r.URL.Path, r.URL.Query()
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		switch r.Method {
		case "POST":
			if q.Has("uploads") {
				fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>upload</UploadId></InitiateMultipartUploadResult>")
				return
			}
			if q.Get("uploadId") != "upload" || !bytes.Contains(body, []byte("ETag")) {
				t.Error("bad completion", string(body))
			}
			for i := 1; i <= len(parts); i++ {
				objects[key] = append(objects[key], parts[fmt.Sprint(i)]...)
			}
			clear(parts)
			fmt.Fprint(w, "<CompleteMultipartUploadResult/>")
		case "PUT":
			if reject && strings.Contains(key, ".transfers/archives/") {
				w.WriteHeader(403)
				return
			}
			if q.Get("uploadId") == "upload" {
				parts[q.Get("partNumber")] = body
				w.Header().Set("ETag", "fixture")
			} else {
				objects[key] = body
			}
		case "GET", "HEAD":
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(404)
				fmt.Fprint(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			if r.Method == "GET" {
				w.Write(data)
			}
		case "DELETE":
			if q.Has("uploadId") {
				clear(parts)
			} else {
				delete(objects, key)
			}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s", r.Method)
		}
	}))
	defer server.Close()
	ctx := t.Context()
	_, db := testLibrary(t, 0)
	cfg := s3TestConfig(server.URL)
	cfg.S3UploadMode = "presigned"
	cfg.S3DownloadMode = "relay"
	cfg.DataRoot = t.TempDir()
	cfg.MaxFileBytes = 1 << 20
	store, err := New(ctx, db, cfg)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(err)
	defer store.Close()
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	for i := range 9 {
		part, err := w.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("item%d.txt", i), Method: zip.Store})
		check(err)
		_, err = io.WriteString(part, strings.Repeat("A", 1<<20))
		check(err)
	}
	check(w.Close())
	raw := data.Bytes()
	job, err := store.CreateArchive(ctx, "one", ArchiveRequest{Operation: "import", Target: "root", Name: "cloud.zip", Size: int64(len(raw))})
	check(err)
	for n := 1; job.State == "uploading"; n++ {
		grant, err := store.ArchivePart(ctx, "one", job.ID)
		check(err)
		if !strings.Contains(grant.URL, "X-Amz-Signature") || !strings.Contains(grant.URL, fmt.Sprintf("partNumber=%d", n)) {
			t.Fatalf("part %d URL", n)
		}
		offset := job.Processed
		req, err := http.NewRequestWithContext(ctx, "PUT", grant.URL, bytes.NewReader(raw[offset:offset+grant.Size]))
		check(err)
		resp, err := server.Client().Do(req)
		check(err)
		check(resp.Body.Close())
		job, err = store.ConfirmArchivePart(ctx, "one", job.ID, offset, resp.Header.Get("ETag"))
		check(err)
	}
	check(store.runArchive(ctx, job))
	file, err := store.Stat(ctx, "one", "/item8.txt")
	check(err)
	if file.Size != 1<<20 {
		t.Fatal(file.Size)
	}
	export, err := store.CreateArchive(ctx, "one", ArchiveRequest{Operation: "export", Name: "one.zip", IDs: []string{file.ID}})
	check(err)
	lock.Lock()
	reject = true
	lock.Unlock()
	check(store.Write(ctx, "one", "/stored.zip", zipFixture(t, 1), 0600, false, false))
	stored, err := store.Stat(ctx, "one", "/stored.zip")
	check(err)
	extract, err := store.CreateArchive(ctx, "one", ArchiveRequest{Operation: "extract", IDs: []string{stored.ID}})
	check(err)
	check(store.runArchive(ctx, extract))
	_, err = store.Stat(ctx, "one", "/stored/file000000.txt")
	check(err)
	if err = store.runArchive(ctx, export); err == nil {
		t.Fatal("reported success for failed S3 upload")
	}
	expire := time.Now().Add(time.Minute)
	read := func(address string, local *os.File, remote io.ReadCloser, job *ent.ArchiveJob) error {
		if local != nil || remote == nil || address != "" {
			return fs.ErrInvalid
		}
		data, err := io.ReadAll(remote)
		if err != nil {
			return err
		}
		if int64(len(data)) != job.Bytes {
			return io.ErrUnexpectedEOF
		}
		z, err := zip.NewReader(bytes.NewReader(data), job.Bytes)
		if err == nil && len(z.File) != 1 {
			return fs.ErrInvalid
		}
		return err
	}
	if err = store.ArchiveDownload(ctx, "one", export.ID, "", expire, read); err == nil {
		t.Fatal("partial result downloadable")
	}
	lock.Lock()
	reject = false
	lock.Unlock()
	export, err = store.ChangeArchive(ctx, "one", export.ID, "retry")
	check(err)
	check(store.runArchive(ctx, export))
	check(store.ArchiveDownload(ctx, "one", export.ID, "", expire, read))
	// Simulate a cascading job deletion before the cached export expires.
	check(db.ArchiveJob.DeleteOneID(export.ID).Exec(ctx))
	check(store.CleanArchives(ctx, time.Now()))
	if _, err = os.Stat(store.archiveDir(export.ID)); err != nil {
		t.Fatal(err)
	}
	pending := queueZip(t, store, raw)
	check(store.runArchive(ctx, pending))
	pending, err = store.ChangeArchive(ctx, "one", pending.ID, "cancel")
	check(err)
	check(store.CleanArchives(ctx, time.Now().Add(48*time.Hour)))
	if _, err = os.Stat(store.archiveDir(export.ID)); !os.IsNotExist(err) {
		t.Fatal("orphan cache retained", err)
	}
	lock.Lock()
	defer lock.Unlock()
	for key := range objects {
		if strings.Contains(key, ".transfers/archives/") {
			t.Errorf("stale archive %s", key)
		}
	}
	if len(parts) != 0 {
		t.Fatal("stale multipart state")
	}
}
