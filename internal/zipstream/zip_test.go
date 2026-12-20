package zipstream

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "archive")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	index, err := os.CreateTemp(t.TempDir(), "index")
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	w := NewWriter(out, index)
	for i, name := range []string{"目录/", "目录/a", "贴纸.png"} {
		var src io.Reader
		if i != 0 {
			src = strings.NewReader(name)
		}
		if err = w.Add(zip.FileHeader{Name: name, Method: zip.Deflate}, src); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(out, w.Size())
	if err != nil || len(z.File) != 3 {
		t.Fatal(err)
	}
	count := 0
	err = Walk(t.Context(), out, w.Size(), func(f *zip.File) error {
		count++
		if f.FileInfo().IsDir() {
			return nil
		}
		r, e := f.Open()
		if e != nil {
			return e
		}
		defer r.Close()
		body, e := io.ReadAll(r)
		if string(body) != f.Name {
			return fmt.Errorf("%s: %q", f.Name, body)
		}
		return e
	})
	if err != nil || count != 3 {
		t.Fatal(count, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(Walk(ctx, out, w.Size(), nil), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}
func TestZIP64(t *testing.T) {
	if testing.Short() {
		t.SkipNow()
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := range 100001 {
		if _, e := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprint(i), Method: zip.Store}); e != nil {
			t.Fatal(e)
		}
	}
	z.SetComment("Clara")
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	count := 0
	if err := Walk(t.Context(), bytes.NewReader(b.Bytes()), int64(b.Len()), func(f *zip.File) error { count++; return nil }); err != nil || count != 100001 {
		t.Fatal(count, err)
	}
}
