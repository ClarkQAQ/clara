package server

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/storage/cloud/api"
)

type stalledAttachment struct {
	*httptest.ResponseRecorder
	deadline time.Time
	writes   int
}

func (w *stalledAttachment) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func (w *stalledAttachment) Write(p []byte) (int, error) {
	w.writes++
	if !w.deadline.IsZero() {
		return 0, os.ErrDeadlineExceeded
	}
	return w.ResponseRecorder.Write(p)
}

func TestServeAttachment(t *testing.T) {
	app := testLibrary(t, 0).app
	api := storageapi.StorageAPI{Context: &app.Context}
	ctx := t.Context()
	const name = "/files/存档.txt"
	const body = "attachment"
	if err := app.Blobs.Write(ctx, "one", name, []byte(body), 0600, true, false); err != nil {
		t.Fatal(err)
	}
	content, err := app.Blobs.DownloadContent(ctx, app.Auth.DB.Client, "one", name)
	if err != nil {
		t.Fatal(err)
	}
	head := httptest.NewRequestWithContext(ctx, http.MethodHead, "/", nil)
	for _, tc := range []struct{ display, want string }{
		{"", "存档.txt"},
		{"a/文\\件\n.txt", "a_文_件_.txt"},
		{"..", "download"},
		{"a" + strings.Repeat("中", 90), "a" + strings.Repeat("中", 84)},
	} {
		response := httptest.NewRecorder()
		api.ServeAttachment(response, head, content, tc.display)
		h := response.Header()
		kind, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
		if err != nil || kind != "attachment" || params["filename"] != tc.want {
			t.Fatalf("disposition: %q, %v", h.Get("Content-Disposition"), err)
		}
		if response.Code != http.StatusOK || response.Body.Len() != 0 || h.Get("ETag") != `"`+content.Revision+`"` ||
			h.Get("Content-Type") != "application/octet-stream" || h.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("HEAD: %d, %v", response.Code, h)
		}
	}
	get := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	stalled := &stalledAttachment{ResponseRecorder: httptest.NewRecorder()}
	api.ServeAttachment(stalled, get, content, "")
	if stalled.writes != 1 || !stalled.deadline.IsZero() || stalled.Body.Len() != 0 {
		t.Fatalf("failed write: %d attempts, deadline %v, body %q", stalled.writes, stalled.deadline, stalled.Body)
	}
	get.Header.Set("Range", "bytes=1-3")
	response := httptest.NewRecorder()
	api.ServeAttachment(response, get, content, "")
	if response.Code != http.StatusPartialContent || response.Body.String() != body[1:4] {
		t.Fatalf("range: %d, %q", response.Code, response.Body)
	}
}
