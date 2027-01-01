package blob

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
)

func TestScanContentReadFailure(t *testing.T) {
	for _, tc := range []struct {
		size int
		err  error
	}{
		{3, io.ErrUnexpectedEOF},
		{512, os.ErrDeadlineExceeded},
		{513, io.ErrUnexpectedEOF},
		{3, io.EOF},
		{512, io.EOF},
	} {
		data := strings.NewReader(strings.Repeat("x", tc.size))
		end := iotest.DataErrReader(io.MultiReader(data, iotest.ErrReader(tc.err)))
		meta, err := scanContent(t.Context(), io.LimitReader(end, int64(tc.size)), 1024, io.Discard)
		if errors.Is(tc.err, io.EOF) {
			if err != nil || meta.Size != int64(tc.size) || meta.kind != "text" {
				t.Errorf("clean EOF after %d: %+v %v", tc.size, meta, err)
			}
		} else if !errors.Is(err, tc.err) {
			t.Errorf("read failure after %d: got %v, want %v", tc.size, err, tc.err)
		}
	}
}
