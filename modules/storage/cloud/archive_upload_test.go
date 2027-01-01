package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/settings/cloud"
)

func TestArchiveSlowPartDoesNotHoldTransferLock(t *testing.T) {
	s, _ := testLibrary(t, 0)
	ctx := t.Context()
	create := func() string {
		t.Helper()
		job, err := s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "import", Name: "test.zip", Target: "root", Size: 4})
		if err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	start := func(key string) (*io.PipeWriter, <-chan error) {
		t.Helper()
		reader, writer := io.Pipe()
		t.Cleanup(func() { writer.Close() })
		done := make(chan error, 1)
		go func() {
			defer reader.Close()
			_, err := s.AppendArchive(ctx, "one", key, 0, 2, reader)
			done <- err
		}()
		if _, err := io.WriteString(writer, "a"); err != nil {
			t.Fatal(err)
		}
		return writer, done
	}
	key, other := create(), create()
	if err := s.RenewArchiveUpload(ctx, "one", key); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("renewed relay archive", err)
	}
	writer, pending := start(key)
	if !s.archives.transfer.TryLock() {
		t.Fatal("reading upload with transfer lock held")
	}
	s.archives.transfer.Unlock()
	if _, err := s.AppendArchive(ctx, "one", other, 0, 4, strings.NewReader("test")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendArchive(ctx, "one", key, 0, 2, strings.NewReader("xy")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, "b"); err != nil {
		t.Fatal(err)
	}
	if err := <-pending; !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale part: %v", err)
	}
	if _, err := s.AppendArchive(ctx, "one", key, 2, 2, strings.NewReader("c")); !errors.Is(err, io.EOF) {
		t.Fatalf("short part: %v", err)
	}
	failed := iotest.DataErrReader(io.MultiReader(strings.NewReader("zz"), iotest.ErrReader(io.ErrUnexpectedEOF)))
	if _, err := s.AppendArchive(ctx, "one", key, 2, 2, failed); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("terminal error: %v", err)
	}
	if _, err := s.AppendArchive(ctx, "one", key, 2, 2, strings.NewReader("cd")); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(s.archiveDir(key), "source.zip"))
	if err != nil || string(content) != "xycd" {
		t.Fatalf("committed bytes %q, %v", content, err)
	}
	checkParts := func(key string) {
		t.Helper()
		if matches, err := filepath.Glob(filepath.Join(s.archiveDir(key), "part-*")); err != nil || len(matches) != 0 {
			t.Fatal(matches, err)
		}
	}
	checkParts(key)

	blocked := create()
	_, result := start(blocked)
	if err := s.CleanArchives(ctx, time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeArchive(ctx, "one", blocked, "cancel"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled read: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel left the read blocked")
	}
	checkParts(blocked)
	if err := s.CleanArchives(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Archive(ctx, "one", blocked); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("cancelled job survived cleanup", err)
	}
}

func TestDirectArchiveProgress(t *testing.T) {
	ctx := t.Context()
	cfg := s3TestConfig("https://s3.test")
	cfg.S3UploadMode = "presigned"
	cfg.BlobGrace = time.Second
	s := openS3TransferStore(t, cfg)
	defer s.Close()
	values := runtimesettings.Defaults()
	values.Overrides = runtimesettings.Limits{HTTPTimeout: time.Second, UploadIdleTimeout: 3 * time.Minute}
	settings, err := runtimesettings.OpenWithDefaults(ctx, s.db, values)
	if err != nil {
		t.Fatal(err)
	}
	s.UseRuntimeSettings(settings)
	start := time.Now()
	if got := s.uploadCleanup(start); got != start.Add(181*time.Second).UnixMilli() {
		t.Fatal("wrong upload cleanup window", got)
	}
	job, err := s.CreateArchive(ctx, "one", ArchiveRequest{Operation: "import", Name: "direct.zip", Target: "root", Size: 8})
	if err != nil {
		t.Fatal(err)
	}
	id := job.ID
	if err := s.RenewArchiveUpload(ctx, "one", id); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("renewed without a multipart upload", err)
	}
	if err := s.saveParts(id, archiveUpload{ID: "fixture"}); err != nil {
		t.Fatal(err)
	}
	part, err := s.ArchivePart(ctx, "one", id)
	if err != nil || part.IdleTimeoutMS != 180000 || part.Size != 8 || part.URL == "" {
		t.Fatalf("part %+v: %v", part, err)
	}
	get := func() *ent.ArchiveJob { return s.db.ArchiveJob.GetX(ctx, id) }
	if get().ExpiresAt < start.Add(s.presignTTL()+181*time.Second).UnixMilli() {
		t.Fatal("grant expired too soon")
	}
	setExpiry := func(at time.Time) int64 {
		return s.db.ArchiveJob.UpdateOneID(id).SetExpiresAt(at.UnixMilli()).SaveX(ctx).ExpiresAt
	}
	before := setExpiry(time.Now().Add(time.Minute))
	for _, tc := range []struct {
		actor            string
		offset, received int64
	}{{"two", 0, 1}, {"one", 0, 9}, {"one", 2, 1}, {"one", 0, 0}} {
		if err := s.ReportArchiveProgress(ctx, tc.actor, id, tc.offset, tc.received); err == nil {
			t.Fatalf("accepted invalid progress %+v", tc)
		}
	}
	if get().ExpiresAt != before {
		t.Fatal("invalid report extended job")
	}
	if err := s.ReportArchiveProgress(ctx, "one", id, 0, 4); err != nil {
		t.Fatal(err)
	}
	if current := get(); current.Processed != 0 || current.ExpiresAt <= before {
		t.Fatal("unexpected progress", current)
	}
	before = setExpiry(time.Now().Add(time.Minute))
	for _, n := range []int64{4, 3} {
		if err := s.ReportArchiveProgress(ctx, "one", id, 0, n); err != nil || get().ExpiresAt != before {
			t.Fatal("stale progress", n, err)
		}
	}
	if err := s.RenewArchiveUpload(ctx, "two", id); !errors.Is(err, fs.ErrNotExist) || get().ExpiresAt != before {
		t.Fatal("renewed another user's upload", err)
	}
	if err := s.RenewArchiveUpload(ctx, "one", id); err != nil {
		t.Fatal(err)
	}
	if current := get(); current.Processed != 0 || current.ExpiresAt <= before {
		t.Fatal("unexpected heartbeat", current)
	}
	if state, err := s.loadParts(id); err != nil || state.Progress != 4 || state.ID != "fixture" {
		t.Fatalf("heartbeat changed part state: %+v %v", state, err)
	}
	setExpiry(time.Now().Add(-time.Second))
	if err := s.RenewArchiveUpload(ctx, "one", id); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("heartbeat revived expired job", err)
	}
	if err := s.ReportArchiveProgress(ctx, "one", id, 0, 6); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("revived expired job", err)
	}
	if _, err := s.ArchivePart(ctx, "one", id); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("issued expired grant", err)
	}
	setExpiry(time.Now().Add(time.Minute))
	if _, err := s.ConfirmArchivePart(ctx, "one", id, 0, "etag"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewArchiveUpload(ctx, "one", id); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("heartbeat renewed queued job", err)
	}
	if err := s.ReportArchiveProgress(ctx, "one", id, 0, 8); !errors.Is(err, ErrVersionConflict) {
		t.Fatal("renewed queued job", err)
	}
}
