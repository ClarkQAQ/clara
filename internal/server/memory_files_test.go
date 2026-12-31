package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	blob "clara/internal/selected/storage/cloud"
)

func TestLibraryMemoryEditor(t *testing.T) {
	fixture := testLibrary(t, 0)
	const root = "/api/library/memory/entry"
	body := []byte(`{"parentId":"root","title":"Title","description":"Summary","tags":["topic"],"markdown":"# Memory"}`)
	created := fixture.request(t, "one", http.MethodPost, root, body, http.StatusCreated)
	var document blob.LibraryMemoryDocument
	if err := json.Unmarshal(created.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if document.Title != "Title" || document.Description != "Summary" || len(document.Tags) != 1 ||
		document.Tags[0] != "topic" || document.Markdown != "# Memory" || document.Entry.ID == "" {
		t.Fatalf("unexpected memory document: %+v", document)
	}
	route := root + "?id=" + document.Entry.ID
	etag := created.Header().Get("ETag")
	read := fixture.request(t, "one", http.MethodGet, route, nil, http.StatusOK)
	if etag == "" || read.Header().Get("ETag") != etag || read.Body.String() != created.Body.String() {
		t.Fatalf("unexpected read: %v %q", read.Header(), read.Body)
	}
	fixture.request(t, "two", http.MethodGet, route, nil, http.StatusNotFound)
	fixture.request(t, "", http.MethodGet, route, nil, http.StatusUnauthorized)

	put := func(token, match string, status int) *httptest.ResponseRecorder {
		t.Helper()
		body := bytes.NewBufferString(`{"title":"Edited title","description":"","tags":[],"markdown":"Edited body"}`)
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPut, route, body)
		request.Header.Set("Authorization", "Bearer "+fixture.token[token])
		request.Header.Set("If-Match", match)
		response := httptest.NewRecorder()
		fixture.app.Handler(fixture.app.Auth.Config).ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("PUT %s: %d, want %d (%q)", route, response.Code, status, response.Body.String())
		}
		return response
	}
	put("one", "", http.StatusPreconditionRequired)
	put("two", etag, http.StatusNotFound)
	saved := put("one", etag, http.StatusOK)
	if saved.Header().Get("ETag") == etag || saved.Header().Get("ETag") == "" {
		t.Fatal("missing changed revision")
	}
	put("one", etag, http.StatusPreconditionFailed)
}

func TestMemoryAndProjectRulesEditors(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	fixture.app.Agents = agent.New(fixture.app.Auth.DB, fixture.app.Blobs, nil, nil, 1, nil).Services
	ctx := t.Context()
	created, err := fixture.app.endpoints().PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{
		Group: &v1.SidebarGroup{Title: "\u9879\u76ee", FolderEntryId: projectFolderFixture(t, fixture.app.Auth.DB, "one", "/\u9879\u76ee")},
	}, fixture.token["one"]))
	if err != nil {
		t.Fatal(err)
	}
	project := created.Msg.Sidebar.Groups[0].Id
	rules, err := blob.ProjectInstructionsFile(ctx, fixture.app.Auth.DB.Client, "one", project)
	if err != nil {
		t.Fatal(err)
	}
	projectRoute := "/api/library/project-instructions?project=" + project
	fixture.request(t, "two", http.MethodGet, projectRoute, nil, http.StatusNotFound)
	fixture.request(t, "two", http.MethodPut, projectRoute, []byte("foreign"), http.StatusNotFound)

	for _, route := range []string{"/api/library/memory", projectRoute} {
		fixture.request(t, "anonymous", http.MethodGet, route, nil, http.StatusUnauthorized)
		initial := fixture.request(t, "one", http.MethodGet, route, nil, http.StatusOK)
		revision := initial.Header().Get("ETag")
		if initial.Body.Len() != 0 || revision == "" || initial.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("invalid empty file %s: %q, %v", route, initial.Body.String(), initial.Header())
		}
		put := func(body, match string, status int) *httptest.ResponseRecorder {
			request := httptest.NewRequestWithContext(ctx, http.MethodPut, route, bytes.NewBufferString(body))
			request.Header.Set("Authorization", "Bearer "+fixture.token["one"])
			request.Header.Set("If-Match", match)
			response := httptest.NewRecorder()
			fixture.app.Handler(fixture.app.Auth.Config).ServeHTTP(response, request)
			if response.Code != status {
				t.Fatalf("PUT %s: %d, want %d (%q)", route, response.Code, status, response.Body.String())
			}
			return response
		}
		put("invalid\x00", revision, http.StatusBadRequest)
		saved := put("# \u8bbe\u7f6e\n", revision, http.StatusNoContent)
		put("stale", revision, http.StatusPreconditionFailed)
		read := fixture.request(t, "one", http.MethodGet, route, nil, http.StatusOK)
		if read.Body.String() != "# \u8bbe\u7f6e\n" || read.Header().Get("ETag") != saved.Header().Get("ETag") {
			t.Fatalf("file or revision changed: %q %v", read.Body.String(), read.Header())
		}
		if route == "/api/library/memory" {
			private := fixture.request(t, "two", http.MethodGet, route, nil, http.StatusOK)
			if private.Body.Len() != 0 {
				t.Fatal("memory crossed account boundary")
			}
			put("", read.Header().Get("ETag"), http.StatusNoContent)
		}
	}
	// The upload passes the HTTP ownership check before the project is deleted.
	body, upload := io.Pipe()
	defer upload.Close()
	pending := httptest.NewRequestWithContext(ctx, http.MethodPut, projectRoute, body)
	pending.Header.Set("Authorization", "Bearer "+fixture.token["one"])
	uploaded := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		defer body.Close()
		result := httptest.NewRecorder()
		fixture.app.Handler(fixture.app.Auth.Config).ServeHTTP(result, pending)
		uploaded <- result
	}()
	if _, err := upload.Write([]byte("\u8fdf\u5230\u7684\u4fdd\u5b58")); err != nil {
		t.Fatalf("start concurrent upload: %v", err)
	}
	_, err = fixture.app.endpoints().DeleteSidebarGroup(ctx, preferenceRequest(&v1.DeleteSidebarGroupRequest{
		Id: project, Version: created.Msg.Sidebar.Version,
	}, fixture.token["one"]))
	if err != nil {
		t.Fatal(err)
	}
	if err := upload.Close(); err != nil {
		t.Fatal(err)
	}
	if result := <-uploaded; result.Code != http.StatusNotFound {
		t.Fatalf("concurrent upload returned %d, want not found: %s", result.Code, result.Body)
	}
	fixture.request(t, "one", http.MethodGet, projectRoute, nil, http.StatusNotFound)
	if body, err := fixture.app.Blobs.Read(ctx, "one", rules); err != nil || string(body) != "# \u8bbe\u7f6e\n" {
		t.Fatalf("project deletion modified physical rules: %q %v", body, err)
	}
}
