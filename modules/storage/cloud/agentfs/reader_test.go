package agentfs

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"testing"
)

func TestWorkspaceStreamingReadPinsRevision(t *testing.T) {
	ctx := t.Context()
	store, _ := workspaceStore(t)
	files := Files{Store: store, Account: "one", Cwd: DefaultCwd}
	data := bytes.Repeat([]byte("0123456789"), 32768)
	if err := store.Write(ctx, "one", "/source", data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	const name = "/mnt/source"
	r, err := files.Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := io.CopyN(io.Discard, r, 512); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, "one", "/source", []byte("edited"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	seeker := r.(io.Seeker)
	for _, part := range []struct {
		offset int64
		whence int
		want   int64
	}{
		{1, io.SeekCurrent, 513}, {-8, io.SeekEnd, int64(len(data) - 8)}, {0, io.SeekStart, 0}, {0, io.SeekEnd, int64(len(data))},
	} {
		position, err := seeker.Seek(part.offset, part.whence)
		if err != nil || position != part.want {
			t.Fatalf("seek %+v = %d, %v", part, position, err)
		}
		got, err := io.ReadAll(io.LimitReader(r, 10))
		if err != nil || !bytes.Equal(got, data[position:min(position+10, int64(len(data)))]) {
			t.Fatalf("position %d = %q, %v", position, got, err)
		}
	}
	if _, err := seeker.Seek(-1, io.SeekStart); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("negative seek: %v", err)
	}
	if got, err := files.ReadAt(ctx, name, 1, 128); err != nil || string(got) != "dited" {
		t.Fatalf("new revision: %q, %v", got, err)
	}
}
