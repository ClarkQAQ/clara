package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"sync/atomic"
	"testing"
	"time"

	"clara/ent/cloud/file"
	cachepolicy "clara/internal/cache"
)

func TestGridPreviews(t *testing.T) {
	s, db := testLibrary(t, 0)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir, err := s.CreateLibraryNode(ctx, "one", "folder", "team", "root")
	check(err)
	empty, err := s.CreateLibraryNode(ctx, "one", "folder", "empty", "root")
	check(err)
	for i := range 4 {
		check(s.Write(ctx, "one", fmt.Sprintf("/team/Page %d.md", i), []byte(fmt.Sprintf("---\ntype: page\ntitle: Page %d\ndescription: short text\n---\nSecret body", i)), 0644, true, true))
	}
	check(s.Write(ctx, "one", "/team/sub/page.md", []byte("---\ntype: page\ntitle: Nested\n---\n"), 0644, true, true))
	var buf bytes.Buffer
	picture := image.NewNRGBA(image.Rect(0, 0, 1024, 512))
	picture.Set(0, 0, color.White)
	check(png.Encode(&buf, picture))
	check(s.Write(ctx, "one", "/team/image.png", buf.Bytes(), 0644, true, true))
	check(s.Write(ctx, "one", "/team/readme.txt", []byte("read me"), 0644, true, true))
	check(db.File.Update().Where(file.AccountIDEQ("one")).SetModifiedAt(1234).Exec(ctx))
	reads := &countingBlobBackend{backend: s.backend}
	s.backend = reads
	entries, err := s.LibraryList(ctx, "one", LibraryFilter{ParentID: dir.ID, Kind: "page"})
	check(err)
	if len(entries.Entries) != 4 || entries.Entries[0].Description != "short text" {
		t.Fatal(entries)
	}
	ids := make([]string, fileBatchSize)
	ids[0] = dir.ID
	ids = append(ids, empty.ID)
	views, err := s.GridPreviews(ctx, "one", ids, nil)
	check(err)
	if len(views) != 2 || views[dir.ID] == nil || views[empty.ID] == nil || len(views[empty.ID].Cover) != 0 {
		t.Fatal(views)
	}
	if n := reads.opens.Load(); n != 0 {
		t.Fatalf("catalog and cover opened %d bodies", n)
	}
	cover := views[dir.ID].Cover
	if len(cover) != 3 || cover[0].Kind != "image" || cover[0].ImageRevision == "" || cover[1].Title != "Page 3" || cover[2].Title != "Page 2" || cover[1].Description != "short text" {
		t.Fatal(cover)
	}
	imageID := cover[0].ID
	item, err := s.LibraryEntry(ctx, "one", imageID)
	check(err)
	if item.BlurHash == "" || item.ImageWidth != 1024 || item.ImageHeight != 512 || item.ImagePreview != cover[0].ImagePreview {
		t.Fatalf("catalog and cover placeholders: %+v, %+v", item.ImagePreview, cover[0].ImagePreview)
	}
	acceptTestShareLink(t, ctx, s, createTestShareLink(t, ctx, s, dir.ID, ShareEditor))
	shared, err := s.GridPreviews(ctx, "two", ids, nil)
	check(err)
	if len(shared) != 1 || shared[dir.ID] == nil || len(shared[dir.ID].Cover) != 3 || shared[dir.ID].Cover[0].ImagePreview != item.ImagePreview {
		t.Fatal(shared)
	}
	thumb, err := s.GridThumbnail(ctx, "two", imageID, "")
	check(err)
	size, err := png.DecodeConfig(bytes.NewReader(thumb.Data))
	check(err)
	if size.Width != 512 || size.Height != 256 {
		t.Fatal(size)
	}
	check(s.RemoveMember(ctx, "one", dir.ID, "two"))
	if _, err = s.GridThumbnail(ctx, "two", imageID, ""); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	shared, err = s.GridPreviews(ctx, "two", ids, nil)
	check(err)
	if len(shared) != 0 {
		t.Fatal(shared)
	}
	check(s.Remove(ctx, "one", dir.Path, true))
	trash, err := s.ListTrash(ctx, "one", "", 10)
	check(err)
	if len(trash) != 1 {
		t.Fatal(trash)
	}
	snapshot := trash[0].ID
	deleted, err := s.GridPreviews(ctx, "one", nil, []string{snapshot})
	check(err)
	if deleted[snapshot] == nil || len(deleted[snapshot].Cover) != 3 || deleted[snapshot].Cover[0].ID != imageID || deleted[snapshot].Cover[0].ImagePreview != item.ImagePreview {
		t.Fatal(deleted[snapshot])
	}
	if _, err = s.GridThumbnail(ctx, "two", imageID, snapshot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	archived, err := s.GridThumbnail(ctx, "one", imageID, snapshot)
	check(err)
	if !bytes.Equal(archived.Data, thumb.Data) {
		t.Fatal("snapshot preview changed")
	}
	check(s.PurgeTrash(ctx, "one", snapshot))
	if _, err = s.GridThumbnail(ctx, "one", imageID, snapshot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

type cancelFirstOpen struct {
	backend
	started chan struct{}
	opening atomic.Bool
}

func (b *cancelFirstOpen) open(ctx context.Context, key string) (io.ReadCloser, error) {
	if b.opening.CompareAndSwap(false, true) {
		close(b.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.backend.open(ctx, key)
}

func TestGridThumbnailCache(t *testing.T) {
	s, backend := blobCacheFixture(t)
	ctx := t.Context()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 720, 360))); err != nil {
		t.Fatal(err)
	}
	// Bypass the raw object cache so every thumbnail regeneration is observable.
	body := append(buf.Bytes(), make([]byte, cachepolicy.BlobObjectMaxBytes)...)
	if err := s.Write(ctx, "one", "/picture.png", body, 0644, true, true); err != nil {
		t.Fatal(err)
	}
	f, err := s.Stat(ctx, "one", "/picture.png")
	if err != nil {
		t.Fatal(err)
	}
	before := backend.opens.Load()
	started := make(chan struct{})
	s.backend = &cancelFirstOpen{backend: backend, started: started}
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		_, err := s.GridThumbnail(first, "one", f.ID, "")
		ended <- err
	}()
	select {
	case <-started:
	case err := <-ended:
		t.Fatalf("expected object read, got %v", err)
	}
	results := make(chan error, 8)
	start := time.Now()
	for range cap(results) {
		go func() {
			_, err := s.GridThumbnail(ctx, "one", f.ID, "")
			results <- err
		}()
	}
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled thumbnail = %v", err)
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	start = time.Now()
	thumb, err := s.GridThumbnail(ctx, "one", f.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("concurrent load %v, cache hit %v, %d source bytes, %d thumbnail bytes", elapsed, time.Since(start), len(body), len(thumb.Data))
	if n := backend.opens.Load() - before; n != 1 {
		t.Fatalf("concurrent requests and cache hit opened %d objects", n)
	}
	s.thumbnails.InvalidateAll()
	if _, err := s.GridThumbnail(ctx, "one", f.ID, ""); err != nil || backend.opens.Load()-before != 2 {
		t.Fatalf("eviction did not trigger one reload: %v", err)
	}
}
