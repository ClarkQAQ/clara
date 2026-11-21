package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara-cloud/internal/blob"
	v1 "clara-cloud/internal/rpc/clara/v1"
)

func TestMemoryAndProjectRulesEditors(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	ctx := t.Context()
	created, err := fixture.app.PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{
		Group: &v1.SidebarGroup{Title: "项目", FolderEntryId: projectFolderFixture(t, fixture.app.Auth.DB, "one", "/项目")},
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
		saved := put("# 设置\n", revision, http.StatusNoContent)
		put("stale", revision, http.StatusPreconditionFailed)
		read := fixture.request(t, "one", http.MethodGet, route, nil, http.StatusOK)
		if read.Body.String() != "# 设置\n" || read.Header().Get("ETag") != saved.Header().Get("ETag") {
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
	_, err = fixture.app.DeleteSidebarGroup(ctx, preferenceRequest(&v1.DeleteSidebarGroupRequest{
		Id: project, Version: created.Msg.Sidebar.Version,
	}, fixture.token["one"]))
	if err != nil {
		t.Fatal(err)
	}
	fixture.request(t, "one", http.MethodGet, projectRoute, nil, http.StatusNotFound)
	body, err := fixture.app.Blobs.Scope(blob.ProjectInstructions).Read(ctx, "one", blob.ProjectInstructionsFile(project))
	if err != nil || len(body) != 0 {
		t.Fatalf("project deletion retained instructions: %s, %v", strings.TrimSpace(string(body)), err)
	}
}
