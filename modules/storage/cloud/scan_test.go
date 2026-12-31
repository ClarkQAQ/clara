package blob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"testing"

	cachepolicy "clara/internal/cache"
	"clara/internal/selected/settings/cloud"
)

type rangeBackend struct {
	*countingBlobBackend
	requested int64
}

func (b *rangeBackend) openRange(ctx context.Context, key string, size, offset, length int64) (io.ReadCloser, error) {
	b.requested += length
	return b.backend.openRange(ctx, key, size, offset, length)
}

func TestScanRangeBoundsAndLimits(t *testing.T) {
	ctx := t.Context()
	store, db := testLibrary(t, 0)
	counter := &rangeBackend{countingBlobBackend: &countingBlobBackend{backend: store.backend}}
	store.backend = counter
	data := bytes.Repeat([]byte("x"), cachepolicy.BlobObjectMaxBytes+1)
	data[len(data)-1] = '!'
	if err := store.Write(ctx, "one", "/large", data, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	content, err := store.DownloadMetadata(ctx, "one", "/large")
	if err != nil {
		t.Fatal(err)
	}
	before := counter.opens.Load()
	for _, test := range []struct {
		offset, limit int64
		want          string
	}{
		{content.Size - 3, math.MaxInt64, "xx!"}, {0, 2, "xx"}, {content.Size, 5, ""}, {1, 0, ""},
	} {
		body, err := store.ReadScanRange(ctx, content, test.offset, test.limit)
		if err != nil || string(body) != test.want {
			t.Fatalf("read %+v = %q, %v", test, body, err)
		}
	}
	if counter.requested != 5 || counter.opens.Load() != before {
		t.Fatalf("range bytes=%d whole opens=%d", counter.requested, counter.opens.Load()-before)
	}
	if _, err := store.ReadScanRange(ctx, content, -1, 1); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := store.ReadScanRange(ctx, content, 0, -1); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
	initial := runtimesettings.Defaults()
	initial.Overrides.TextBytes = content.Size - 1
	settings, err := runtimesettings.OpenWithDefaults(ctx, db, initial)
	if err != nil {
		t.Fatal(err)
	}
	store.UseRuntimeSettings(settings)
	if _, err := store.ReadScanRange(ctx, content, content.Size-1, 1); !errors.Is(err, ErrTreeLimit) {
		t.Fatalf("partial read bypassed text limit: %v", err)
	}
}
