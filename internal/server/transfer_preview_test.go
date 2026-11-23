package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
		{"document.docx", "PK\x03\x04", previewDOCX},
		{"sheet.xlsx", "PK\x03\x04", previewXLSX},
		{"slides.pptx", "PK\x03\x04", previewPPTX},
		{"sheet.CSV", "\ufeff\u6807\u9898,\u680f\u76ee\r\n1,2\r\n", "text/csv"},
		{"sheet.tsv", "\u680f\u76ee\t1\n", "text/tab-separated-values"},
		{"note.md", "# \u6807\u9898\n", "text/markdown"},
		{"empty.txt", "", "text/plain"},
		{"empty.png", "", previewUnknown},
		{"phony.png", "<!doctype html><p>\u5185\u5bb9</p>", "text/plain"},
		{"shape.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`, "text/plain"},
		{"archive.zip", "PK\x03\x04", previewUnknown},
		{"bracket.bin", "\xfd\xff\x00\x01", previewUnknown},
	} {
		t.Run(item.name, func(t *testing.T) {
			if got := previewFileType(item.name, []byte(item.body), true); got != item.mediaType {
				t.Fatalf("MIME = %q, want %q", got, item.mediaType)
			}
		})
	}
	prefix := []byte(strings.Repeat("a", 511) + "\u6625")[:512]
	if got := previewFileType("note.txt", prefix, false); got != "text/plain" {
		t.Fatalf("text with a split character = %q", got)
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
		req := httptest.NewRequest(item.method, grant.URL, nil).WithContext(t.Context())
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
	var plan transferUploadPlan
	if err := json.Unmarshal(res.Body.Bytes(), &plan); err != nil || plan.Headers["If-Match"] != current {
		t.Fatalf("workspace save plan = %q, %v", res.Body.Bytes(), err)
	}
	save := func(draft string, want int) string {
		t.Helper()
		req := httptest.NewRequest(plan.Method, plan.URL, strings.NewReader(draft)).WithContext(t.Context())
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
