package agentfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"testing"

	"clara-cloud/internal/blob"
	corefs "clara-code/pkg/tool/fs"
)

func TestImageSourcePinsPathAndChecksRevision(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = "/first/\u56fe\u7247.png"
	const other = "/second/\u56fe\u7247.png"
	if err := store.Write(ctx, "one", name, []byte("first"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", other, []byte("second"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	cwd := "local:///mnt/space/first"
	files := Files{Store: store, Account: "one", CwdSource: func() string { return cwd }}
	source, err := files.ReadImageSource(ctx, "\u56fe\u7247.png", 5)
	canonical := (Target{Scheme: "local", Path: SpaceRoot + name}).String()
	if err != nil || source.Canonical != canonical || source.Name != "\u56fe\u7247.png" || string(source.Data) != "first" || source.Revision == "" || source.Sensitive {
		t.Fatalf("initial source: %+v, %v", source, err)
	}
	if _, err := files.ReadImageSource(ctx, "\u56fe\u7247.png", 4); !errors.Is(err, ErrImageSourceTooLarge) {
		t.Fatalf("oversize source: %v", err)
	}
	source.Data = nil
	cwd = "local:///mnt/space/second"
	if err := files.ValidateImageSource(ctx, source, 5); err != nil {
		t.Fatalf("source lost after working directory changed: %v", err)
	}
	if err := store.Write(ctx, "one", name, []byte("other"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	if err := files.ValidateImageSource(ctx, source, 5); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("changed source: %v", err)
	}
}

func TestImageSourceRechecksSharedGrant(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	const name = "/shared/screenshot.png"
	if err := store.Write(ctx, "one", name, []byte("picture"), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	entry, err := store.Stat(ctx, "one", "/shared")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InviteMember(ctx, "one", entry.ID, "two@test.local", blob.ShareViewer); err != nil {
		t.Fatal(err)
	}
	if err := store.RespondToInvite(ctx, "two", entry.ID, true); err != nil {
		t.Fatal(err)
	}
	files := Files{Store: store, Account: "two"}
	unreadable := SharedRoot + "/" + entry.ID + "/unavailable.png"
	if _, err := files.ReadImageSource(ctx, unreadable, 20); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unavailable shared source: %v", err)
	}
	source, err := files.ReadImageSource(ctx, SharedRoot+"/"+entry.ID+"/screenshot.png", 20)
	if err != nil || !source.Sensitive || string(source.Data) != "picture" {
		t.Fatalf("shared source: %+v, %v", source, err)
	}
	if err := store.RemoveMember(ctx, "one", entry.ID, "two"); err != nil {
		t.Fatal(err)
	}
	if err := files.ValidateImageSource(ctx, source, 20); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("shared source after revocation: %v", err)
	}
}

type imageSourceFS struct {
	corefs.FS
	data []byte
	size int64
}

func (f imageSourceFS) Stat(context.Context, corefs.Path) (corefs.Entry, error) {
	return corefs.Entry{Mode: 0600, Size: f.size}, nil
}

func (f imageSourceFS) Open(context.Context, corefs.Path) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

func TestRemoteImageSourceChecksActualLengthAndRevision(t *testing.T) {
	ctx := t.Context()
	target := Target{Scheme: "sftp", Alias: "host", Path: "/screen.png"}
	storage := imageSourceFS{size: 4, data: []byte("picture")}
	if _, err := readRemoteImageSource(ctx, storage, target, 4, ""); !errors.Is(err, ErrImageSourceTooLarge) {
		t.Fatalf("oversize remote source after stat: %v", err)
	}
	source, err := readRemoteImageSource(ctx, storage, target, 7, "")
	if err != nil || source.Canonical != target.String() || string(source.Data) != "picture" || source.Revision == "" {
		t.Fatalf("remote source: %+v, %v", source, err)
	}
	storage.data = []byte("changed")
	if _, err := readRemoteImageSource(ctx, storage, target, 7, source.Revision); !errors.Is(err, blob.ErrVersionConflict) {
		t.Fatalf("changed remote source: %v", err)
	}
}
