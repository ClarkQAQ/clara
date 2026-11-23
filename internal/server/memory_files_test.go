package server

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	v1 "clara-cloud/internal/rpc/clara/v1"
)

func TestMemoryAndProjectRulesEditors(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	fixture.app.Agents = agent.New(fixture.app.Auth.DB, fixture.app.Blobs, nil, nil, 1, nil)
	ctx := t.Context()
	created, err := fixture.app.PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{
		Group: &v1.SidebarGroup{Title: "\u9879\u76ee", FolderEntryId: projectFolderFixture(t, fixture.app.Auth.DB, "one", "/\u9879\u76ee")},
	}, fixture.token["one"]))
	if err != nil {
		t.Fatal(err)
	}
	project := created.Msg.Sidebar.Groups[0].Id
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
			request := httptest.NewRequest(http.MethodPut, route, bytes.NewBufferString(body)).WithContext(ctx)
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
	pending := httptest.NewRequest(http.MethodPut, projectRoute, body).WithContext(ctx)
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
	_, err = fixture.app.DeleteSidebarGroup(ctx, preferenceRequest(&v1.DeleteSidebarGroupRequest{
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
	if _, err := fixture.app.Blobs.Scope(blob.ProjectInstructions).Read(ctx, "one", blob.ProjectInstructionsFile(project)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted project rules returned %v, want not found", err)
	}
}
