package blob

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/iotest"

	ent "clara/ent/cloud"
	"clara/internal/selected/settings/cloud"
)

func TestScopedStageContent(t *testing.T) {
	ctx := t.Context()
	files, db := testLibrary(t, 0)
	var doc bytes.Buffer
	z := zip.NewWriter(&doc)
	for _, name := range []string{"[Content_Types].xml", "word/document.xml"} {
		if _, err := z.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	values := runtimesettings.Defaults()
	values.Storage.MaxFileBytes = 16
	values.Overrides.OfficeBytes = int64(doc.Len())
	values.Overrides.TextBytes = 1024
	settings, err := runtimesettings.OpenWithDefaults(ctx, db, values)
	if err != nil {
		t.Fatal(err)
	}
	files.UseRuntimeSettings(settings)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	for _, data := range [][]byte{make([]byte, 16), bytes.Repeat([]byte("a"), 1024)} {
		staged, err := files.StageContent(ctx, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if staged.Size != int64(len(data)) || staged.kind != FileKind(data) {
			t.Fatalf("staged %d bytes as %q", staged.Size, staged.kind)
		}
		if err := staged.Close(); err != nil {
			t.Fatal(err)
		}
	}
	checkLimit := func(data []byte, kind string, limit int64) {
		t.Helper()
		stage, err := files.Scope(Space).StageContent(ctx, bytes.NewReader(data))
		sizeErr, ok := errors.AsType[*FileSizeError](err)
		if stage != nil || !ok || sizeErr.Kind != kind || sizeErr.Limit != limit || !errors.Is(err, ErrTreeLimit) {
			t.Fatalf("expected %s limit %d, got %+v, %v", kind, limit, stage, err)
		}
	}
	checkLimit(make([]byte, 17), "file", 16)
	checkLimit(bytes.Repeat([]byte("a"), 1025), "text", 1024)
	checkLimit(append(doc.Bytes(), make([]byte, 1025)...), "file", 1024)
	office, err := files.StageContent(ctx, bytes.NewReader(doc.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	updated := settings.Current()
	updated.Revision++
	updated.Overrides.OfficeBytes--
	settings.PublishCommitted(updated)
	checkLimit(doc.Bytes(), "office", int64(doc.Len()-1))
	err = files.WriteScoped(ctx, "one", []string{"one"}, func(_ *ent.Tx, batch *ScopedWrite) error {
		w, err := batch.For("one", Space)
		if err != nil {
			return err
		}
		return w.WriteStaged("/renamed.data", office)
	})
	if sizeErr, ok := errors.AsType[*FileSizeError](err); !ok || sizeErr.Kind != "office" || sizeErr.Limit != updated.Overrides.OfficeBytes {
		t.Fatalf("publication ignored updated Office limit: %v", err)
	}
	if err := office.Close(); err != nil {
		t.Fatal(err)
	}

	if staged, err := files.StageContent(ctx, iotest.ErrReader(io.ErrClosedPipe)); staged != nil || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("interrupted read: %+v, %v", staged, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if staged, err := files.StageContent(canceled, strings.NewReader("x")); staged != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: %+v, %v", staged, err)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Fatalf("stage cleanup: %v, %v", left, err)
	}
}

func TestScopedDownloadContent(t *testing.T) {
	ctx := t.Context()
	files, db := testLibrary(t, 0)
	const scope = "record-attachments"
	const name = "/folder/file"
	record := files.Scope(scope)
	policy := func(path string) error {
		if path == "/private" {
			return fs.ErrPermission
		}
		return nil
	}
	scopePolicies[scope] = policy
	defer delete(scopePolicies, scope)

	staged, err := record.StageContent(ctx, strings.NewReader("original"))
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Close()
	var original DownloadContent
	publish := func(abort bool) error {
		return files.WriteScoped(ctx, "two", []string{"one"}, func(tx *ent.Tx, batch *ScopedWrite) error {
			w, err := batch.For("one", scope)
			if err != nil {
				return err
			}
			if err := w.WriteStaged(name, staged); err != nil {
				return err
			}
			if abort {
				return fs.ErrPermission
			}
			original, err = record.DownloadContent(ctx, tx.Client(), "one", name)
			return err
		})
	}
	if err := publish(true); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := record.DownloadContent(ctx, db.Client, "one", name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rollback leaked file: %v", err)
	}
	if err := publish(false); err != nil {
		t.Fatal(err)
	}
	if err := files.WriteScoped(ctx, "one", []string{"one"}, func(tx *ent.Tx, batch *ScopedWrite) error {
		w, err := batch.For("one", scope)
		if err != nil {
			return err
		}
		if err := w.Move(name, "/moved"); err != nil {
			return err
		}
		if _, err := record.DownloadContent(ctx, tx.Client(), "one", name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("old path still resolved: %v", err)
		}
		return w.Write(name, []byte("replacement"))
	}); err != nil {
		t.Fatal(err)
	}
	if data, err := files.ReadDownload(ctx, original); err != nil || string(data) != "original" {
		t.Fatalf("revision changed: %q, %v", data, err)
	}

	if err := db.Read(ctx, func(tx *ent.Tx) error {
		for _, tc := range []struct {
			owner, path string
			want        error
		}{
			{"one", "/private", fs.ErrPermission},
			{"one", "/folder", fs.ErrNotExist},
			{"one", "/folder//file", fs.ErrInvalid},
			{"one", "/", fs.ErrInvalid},
			{"two", name, fs.ErrNotExist},
		} {
			if _, err := record.DownloadContent(ctx, tx.Client(), tc.owner, tc.path); !errors.Is(err, tc.want) {
				t.Fatalf("%s %q: %v", tc.owner, tc.path, err)
			}
		}
		current, err := record.DownloadContent(ctx, tx.Client(), "one", name)
		if err == nil && current.Revision == original.Revision {
			t.Fatal("replacement resolved the old revision")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	delete(scopePolicies, scope)
	if _, err := record.DownloadContent(ctx, db.Client, "one", "/moved"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unregistered scope: %v", err)
	}
	scopePolicies[scope] = policy
	if current, err := record.DownloadContent(ctx, db.Client, "one", "/moved"); err != nil || current.Revision != original.Revision {
		t.Fatalf("restored scope: %+v, %v", current, err)
	}
}
