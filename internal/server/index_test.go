package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"clara/internal/blob"
)

func TestLibraryIndexManagement(t *testing.T) {
	fixture := testLibrary(t, 0)
	const root = "/api/library/index"
	const folder = root + "?path=/topics"
	const file = root + "/file?path=/note.md"
	const nested = root + "/file?path=/topics/note.md"
	fixture.request(t, "", http.MethodGet, root, nil, 401)
	if response := fixture.request(t, "one", http.MethodPost, folder, nil, 405); response.Header().Get("Allow") != "GET" {
		t.Fatalf("unexpected allowed methods: %s", response.Header().Get("Allow"))
	}
	fixture.request(t, "one", http.MethodGet, folder, nil, 400)
	fixture.request(t, "one", http.MethodGet, nested, nil, 400)
	fixture.request(t, "one", http.MethodPut, nested, []byte("nested memory"), 400)
	fixture.request(t, "one", http.MethodPut, root+"/file?path=/binary.txt", []byte("plain text"), 400)
	fixture.request(t, "one", http.MethodPut, file, []byte("---\nname: \u4f7f\u7528\u504f\u597d\n---\n\u5e73\u65f6\u504f\u597d\u4e2d\u6587\u56de\u590d"), 204)
	fixture.request(t, "one", http.MethodPut, file, []byte("clobbered"), 409)
	fixture.request(t, "one", http.MethodPut, file+"&overwrite=1", []byte("unchecked"), 428)
	fixture.request(t, "two", http.MethodGet, file, nil, 404)
	fixture.request(t, "two", http.MethodDelete, file, nil, 404)
	fixture.request(t, "one", http.MethodGet, "/api/files?path=/note.md", nil, 404)
	fixture.request(t, "one", http.MethodDelete, root+"/file?path=/", nil, 400)
	loaded := fixture.request(t, "one", http.MethodGet, file, nil, 200)
	revision := loaded.Header().Get("ETag")
	if revision == "" || loaded.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("missing ETag or text content type: %+v", loaded.Header())
	}
	search := func(owner, term string) []blob.IndexDocument {
		t.Helper()
		response := fixture.request(t, owner, http.MethodGet, root+"?term="+url.QueryEscape(term), nil, 200)
		var page blob.IndexPage
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || page.Files == nil {
			t.Fatalf("invalid index response: %s %v", response.Body, err)
		}
		return page.Files
	}
	initial := search("one", "\u4f7f\u7528\u504f\u597d")
	if len(initial) != 1 || initial[0].Name != "\u4f7f\u7528\u504f\u597d" || initial[0].Revision != strings.Trim(revision, `"`) || initial[0].Snippet != "" {
		t.Fatalf("unexpected search results: %+v", initial)
	}
	if hits := search("one", "\u4e2d\u6587"); len(hits) != 0 || !strings.Contains(loaded.Body.String(), "\u4e2d\u6587") {
		t.Fatalf("unexpected memory body search or read: %+v, %q", hits, loaded.Body.String())
	}
	if other := search("two", "\u4f7f\u7528\u504f\u597d"); len(other) != 0 {
		t.Fatalf("search leaked another account's documents: %+v", other)
	}
	for _, update := range []struct {
		body string
		want int
	}{{"# New title\nUnique replacement", 204}, {"stale write", 412}} {
		request := httptest.NewRequest(http.MethodPut, file+"&overwrite=1", strings.NewReader(update.body)).WithContext(t.Context())
		request.Header.Set("Authorization", "Bearer "+fixture.token["one"])
		request.Header.Set("If-Match", revision)
		response := httptest.NewRecorder()
		fixture.app.Handler(fixture.app.Auth.Config).ServeHTTP(response, request)
		if response.Code != update.want {
			t.Fatalf("update got %d, want %d: %s", response.Code, update.want, response.Body)
		}
	}
	fixture.request(t, "one", http.MethodPost, file+"&to=/topics/renamed.md", nil, 400)
	fixture.request(t, "one", http.MethodPost, file+"&to=/renamed.md", nil, 204)
	if hits := search("one", "renamed"); len(hits) != 1 || hits[0].Path != "/renamed.md" || hits[0].Name != "renamed" {
		t.Fatalf("search after edit and rename: %+v", hits)
	}
	if hits := search("one", "unique replacement"); len(hits) != 0 {
		t.Fatalf("search returned body-only matches: %+v", hits)
	}
	fixture.request(t, "one", http.MethodDelete, root+"/file?path=/renamed.md", nil, 204)
	if hits := search("one", "renamed"); len(hits) != 0 {
		t.Fatalf("search returned removed memory: %+v", hits)
	}
}

func TestIndexTransferRejectsNestedPaths(t *testing.T) {
	fixture := testLibrary(t, 0)
	const target = `"target":{"kind":"index","path":"/topics/note.md"}`
	fixture.request(t, "one", http.MethodPost, "/api/transfers/uploads", []byte(`{`+target+`,"size":1}`), http.StatusBadRequest)
	fixture.request(t, "one", http.MethodPost, "/api/transfers/downloads", []byte(`{`+target+`,"purpose":"read"}`), http.StatusBadRequest)
}
