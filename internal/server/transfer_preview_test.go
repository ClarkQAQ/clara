package server

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	blob "clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/api"
	"github.com/google/uuid"
)

func TestTransferPreviewType(t *testing.T) {
	for _, item := range []struct {
		name, body, mediaType string
	}{
		{"image.data", "\x89PNG\r\n\x1a\n", "image/png"},
		{"voice.wav", "RIFF\x00\x00\x00\x00WAVEfmt ", "audio/wav"},
		{"voice.mp3", "\xff\xfb\x90\x00", "audio/mpeg"},
		{"audio.m4a", "\x00\x00\x00\x18ftypM4A \x00\x00\x00\x00", "audio/mp4"},
		{"video.mp4", "\x00\x00\x00\x18ftypisom\x00\x00\x00\x00", "video/mp4"},
		{"photo.avif", "\x00\x00\x00\x18ftypavif\x00\x00\x00\x00", "image/avif"},
		{"document.pdf", "%PDF-1.7", "application/pdf"},
		{"renamed.txt", "%PDF-1.7", "application/pdf"},
		{"document.docx", "PK\x03\x04", storageapi.PreviewDOCX},
		{"sheet.xlsx", "PK\x03\x04", storageapi.PreviewXLSX},
		{"slides.pptx", "PK\x03\x04", storageapi.PreviewPPTX},
		{"sheet.CSV", "\ufeff\u6807\u9898,\u680f\u76ee\r\n1,2\r\n", "text/csv"},
		{"sheet.tsv", "\u680f\u76ee\t1\n", "text/tab-separated-values"},
		{"note.md", "# \u6807\u9898\n", "text/markdown"},
		{"empty.txt", "", "text/plain"},
		{"empty.CSS", "", "text/plain"},
		{"empty.html", "", "text/plain"},
		{"empty.JSON", "", "text/plain"},
		{"empty.md", "", "text/markdown"},
		{"empty.csv", "", "text/csv"},
		{"empty.tsv", "", "text/tab-separated-values"},
		{"empty.png", "", storageapi.PreviewUnknown},
		{"empty.bin", "", storageapi.PreviewUnknown},
		{"page.html", "<!doctype html><p>Source</p>", "text/plain"},
		{"image.css", "\x89PNG\r\n\x1a\n", "image/png"},
		{"image.json", "\x89PNG\r\n\x1a\n", "image/png"},
		{"utf16le.txt", "\xff\xfea\x00", storageapi.PreviewUnknown},
		{"utf16be.css", "\xfe\xff\x00A", storageapi.PreviewUnknown},
		{"phony.png", "<!doctype html><p>\u5185\u5bb9</p>", "text/plain"},
		{"shape.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`, "text/plain"},
		{"archive.zip", "PK\x03\x04", storageapi.PreviewUnknown},
		{"bracket.bin", "\xfd\xff\x00\x01", storageapi.PreviewUnknown},
	} {
		t.Run(item.name, func(t *testing.T) {
			if got := storageapi.PreviewFileType(item.name, []byte(item.body), true); got != item.mediaType {
				t.Fatalf("MIME = %q, want %q", got, item.mediaType)
			}
		})
	}
	prefix := []byte(strings.Repeat("a", 511) + "\u6625")[:512]
	if got := storageapi.PreviewFileType("note.txt", prefix, false); got != "text/plain" {
		t.Fatalf("text with a split character = %q", got)
	}
}

func TestTransferPreviewRenamedOffice(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct{ file, part, want string }{
		{"renamed.txt", "word/document.xml", storageapi.PreviewDOCX},
		{"renamed.docx", "xl/workbook.xml", storageapi.PreviewXLSX},
		{"slides.zip", "ppt/presentation.xml", storageapi.PreviewPPTX},
		{"generic.xlsx", "notes.txt", storageapi.PreviewUnknown},
	} {
		var source bytes.Buffer
		z := zip.NewWriter(&source)
		for _, part := range []string{"[Content_Types].xml", tc.part} {
			w, err := z.CreateHeader(&zip.FileHeader{Name: part, Method: zip.Store})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(make([]byte, 1024)); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		name := "/" + tc.file
		if err := fixture.app.Blobs.Write(t.Context(), "one", name, source.Bytes(), 0600, false, false); err != nil {
			t.Fatal(err)
		}
		grant := prepareTestDownload(t, fixture, "one", fmt.Sprintf(`{"target":{"kind":"file","path":%q},"purpose":"preview"}`, name))
		if grant.ContentType != tc.want {
			t.Fatalf("%s: expected %s, got %s", name, tc.want, grant.ContentType)
		}
	}
}

func TestTransferPreviewEmptyText(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	const name = "/empty.html"
	if err := fixture.app.Blobs.Write(t.Context(), "one", name, nil, 0600, false, false); err != nil {
		t.Fatal(err)
	}
	grant := prepareTestDownload(t, fixture, "one", `{"target":{"kind":"file","path":"/empty.html"},"purpose":"preview"}`)
	if grant.ContentType != "text/plain" || grant.Size != 0 {
		t.Fatalf("empty text preview grant = %+v", grant)
	}
	response := fixture.request(t, "", http.MethodGet, grant.URL, nil, http.StatusOK)
	header := response.Header()
	if response.Body.Len() != 0 || header.Get("Content-Type") != "text/plain; charset=utf-8" ||
		header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("empty text preview response body size = %d, headers = %v", response.Body.Len(), header)
	}
}

func TestTransferPreviewStagedText(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, item := range []struct{ name, body string }{
		{"page.html", "<!doctype html><h1>Draft</h1>\r\n"},
		{"data.json", "\ufeff{\r\n  \"id\": 9007199254740993\r\n}\r\n"},
		{"draft.json", `{"unfinished":`},
		{"empty.json", ""},
	} {
		t.Run(item.name, func(t *testing.T) {
			name := "/files/" + uuid.NewString() + "/" + item.name
			intent := fmt.Sprintf(`{"target":{"kind":"conversation_upload","path":%q},"size":%d}`, name, len(item.body))
			prepared := fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads", []byte(intent), http.StatusOK)
			var plan storageapi.TransferUploadPlan
			if err := json.Unmarshal(prepared.Body.Bytes(), &plan); err != nil {
				t.Fatal(err)
			}
			if plan.Mode != "relay" || plan.Method != http.MethodPut {
				t.Fatalf("unexpected conversation upload plan: %+v", plan)
			}
			uploaded := fixture.request(t, "one", plan.Method, plan.URL, []byte(item.body), http.StatusOK)
			var ref struct{ Path string }
			if err := json.Unmarshal(uploaded.Body.Bytes(), &ref); err != nil {
				t.Fatal(err)
			}
			name = ref.Path

			preview := fmt.Sprintf(`{"target":{"kind":"conversation_file","path":%q},"purpose":"preview"}`, name)
			fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", []byte(preview), http.StatusNotFound)
			grant := prepareTestDownload(t, fixture, "one", preview)
			if grant.ContentType != "text/plain" || grant.Size != int64(len(item.body)) {
				t.Fatalf("staged text preview grant = %+v", grant)
			}
			response := fixture.request(t, "", http.MethodGet, grant.URL, nil, http.StatusOK)
			header := response.Header()
			if response.Body.String() != item.body || header.Get("Content-Type") != "text/plain; charset=utf-8" ||
				header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || header.Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("staged text preview returned %q (%v), want %q as plain text", response.Body.String(), header, item.body)
			}
		})
	}
}

func TestTransferPreviewPrivateRangesAndRevisions(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Auth.Config.WebSessionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	const intent = "{\"target\":{\"kind\":\"file\",\"path\":\"/\u507d\u88c5.png\"},\"purpose\":\"preview\"}"
	const name = "/\u507d\u88c5.png"
	const body = "<!DOCTYPE html>hello world"
	if err := fixture.app.Blobs.Write(t.Context(), "one", name, []byte(body), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "", http.MethodPost, "/api/transfers/downloads", []byte(intent), http.StatusUnauthorized)
	fixture.request(t, "two", http.MethodPost, "/api/transfers/downloads", []byte(intent), http.StatusNotFound)
	grant := prepareTestDownload(t, fixture, "one", intent)
	if grant.ContentType != "text/plain" || grant.Size != int64(len(body)) {
		t.Fatalf("preview grant = %+v", grant)
	}
	app := fixture.app.Handler(fixture.app.Auth.Config)
	for _, item := range []struct {
		method, rangeValue, ifRange, ifNoneMatch string
		status                                   int
		body, contentRange                       string
	}{
		{http.MethodHead, "", "", "", http.StatusOK, "", ""},
		{http.MethodGet, "bytes=15-19", "", "", http.StatusPartialContent, "hello", "bytes 15-19/26"},
		{http.MethodGet, "bytes=-5", "", "", http.StatusPartialContent, "world", "bytes 21-25/26"},
		{http.MethodGet, "bytes=21-", "", "", http.StatusPartialContent, "world", "bytes 21-25/26"},
		{http.MethodGet, "bytes=26-", "", "", http.StatusRequestedRangeNotSatisfiable, "", "bytes */26"},
		{http.MethodGet, "bytes=0-2", `"older"`, "", http.StatusOK, body, ""},
		{http.MethodGet, "bytes=0-2", "", `"` + grant.Revision + `"`, http.StatusNotModified, "", ""},
	} {
		req := httptest.NewRequestWithContext(t.Context(), item.method, grant.URL, nil)
		req.Header.Set("Range", item.rangeValue)
		req.Header.Set("If-Range", item.ifRange)
		req.Header.Set("If-None-Match", item.ifNoneMatch)
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != item.status || res.Body.String() != item.body || res.Header().Get("Content-Range") != item.contentRange {
			t.Fatalf("%s %s (%s, %s) = %d %q %v", item.method, item.rangeValue, item.ifRange, item.ifNoneMatch, res.Code, res.Body.String(), res.Header())
		}
		if res.Code < 300 && (res.Header().Get("Content-Type") != "text/plain; charset=utf-8" || res.Header().Get("X-Content-Type-Options") != "nosniff" || res.Header().Get("Cache-Control") != "private, no-store" || res.Header().Get("Location") != "") {
			t.Fatalf("unsafe preview response: %v", res.Header())
		}
	}
	if err := fixture.app.Blobs.Write(t.Context(), "one", name, []byte("different content"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "", http.MethodGet, grant.URL, nil, http.StatusNotFound)
}

func TestTransferUploadConditionalWorkspaceRelay(t *testing.T) {
	fixture := testLibrary(t, 0)
	const name = "/notes.md"
	if err := fixture.app.Blobs.Write(t.Context(), "one", name, []byte("first"), 0644, false, false); err != nil {
		t.Fatal(err)
	}
	current := fixture.request(t, "one", http.MethodHead, "/api/files?path="+name, nil, http.StatusOK).Header().Get("ETag")
	const route = "/api/transfers/uploads"
	const body = "second"
	input := []byte(fmt.Sprintf(`{"target":{"kind":"file","path":%q},"size":%d,"overwrite":true,"revision":%q}`, name, len(body), current))
	res := fixture.request(t, "one", http.MethodPost, route, input, http.StatusOK)
	var plan storageapi.TransferUploadPlan
	if err := json.Unmarshal(res.Body.Bytes(), &plan); err != nil || plan.Headers["If-Match"] != current {
		t.Fatalf("workspace save plan = %q, %v", res.Body.Bytes(), err)
	}
	save := func(draft string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), plan.Method, plan.URL, strings.NewReader(draft))
		req.Header.Set("Authorization", "Bearer "+fixture.token["one"])
		req.Header.Set("If-Match", plan.Headers["If-Match"])
		res := httptest.NewRecorder()
		fixture.app.Handler(fixture.app.Auth.Config).ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("save = %d, want %d: %s", res.Code, want, res.Body.String())
		}
		return res.Header().Get("ETag")
	}
	updated := save(body, http.StatusNoContent)
	save("stale!", http.StatusPreconditionFailed)
	got := fixture.request(t, "one", http.MethodGet, "/api/files?path="+name, nil, http.StatusOK)
	if updated == "" || updated == current || got.Header().Get("ETag") != updated || got.Body.String() != body {
		t.Fatalf("saved revision/body = %q %q %q", updated, got.Header().Get("ETag"), got.Body.String())
	}
	entry, err := fixture.app.Blobs.Stat(t.Context(), "one", name)
	if err != nil || entry.Mode.Perm() != 0644 {
		t.Fatalf("saved mode = %v, %v", entry.Mode, err)
	}
}

func TestTransferPreviewBlurHash(t *testing.T) {
	f := testLibrary(t, 0)
	ctx := t.Context()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 48, 24))); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Blobs.Write(ctx, "one", "/image.png", buf.Bytes(), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	upload, _, err := f.app.Blobs.CreateChatUpload(ctx, "one", "key", "attachment.png", bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	var page blob.LibraryPage
	res := f.request(t, "one", "GET", "/api/library/entries?kind=image", nil, 200)
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || len(page.Entries) != 1 {
		t.Fatalf("%s: %v", res.Body.String(), err)
	}
	picture := page.Entries[0]
	if picture.BlurHash == "" || picture.ImageWidth != 48 || picture.ImageHeight != 24 {
		t.Fatal(picture)
	}
	for _, target := range []string{
		`{"kind":"file","path":"/image.png"}`,
		fmt.Sprintf(`{"kind":"library","entryId":%q}`, picture.ID),
		fmt.Sprintf(`{"kind":"conversation_file","path":%q}`, upload.Path),
	} {
		preview := prepareTestDownload(t, f, "one", fmt.Sprintf(`{"target":%s,"purpose":"preview"}`, target))
		if preview.ImagePreview != picture.ImagePreview {
			t.Errorf("%s: %+v", target, preview.ImagePreview)
		}
		download := prepareTestDownload(t, f, "one", fmt.Sprintf(`{"target":%s,"purpose":"download"}`, target))
		if download.ImagePreview != (blob.ImagePreview{}) {
			t.Errorf("unexpected download metadata: %+v", download.ImagePreview)
		}
	}
}
