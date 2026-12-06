package server

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
)

func TestAppPageRouting(t *testing.T) {
	const shell = "<!doctype html><title>test app shell</title>"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(shell), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	for _, path := range []string{"/", "/calendar?view=month", "/calendar/", "/calendar/reminders", "/calendar/reminders/", "/admin/diagnostics", "/admin/backup", "/spaces/team_01/pages/notes.2/"} {
		t.Run(path, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(method, path, nil))
				wantBody := shell
				if method == http.MethodHead {
					wantBody = ""
				}
				if response.Code != http.StatusOK || response.Body.String() != wantBody {
					t.Errorf("%s %s: status %d, body %q", method, path, response.Code, response.Body.String())
				}
			}
		})
	}
	for _, path := range []string{"/calendar/extra", "/calendar/reminders/extra", "/admin/unknown", "/spaces/team/notes", "/api/calendar", "/assets/missing.js"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", path, response.Code)
		}
	}
}

func TestPWAResources(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"index.html":                     "<!doctype html><title>Clara</title>",
		"manifest.webmanifest":           `{"name":"Clara"}`,
		"service-worker.js":              "void self",
		"assets/versioned/index-hash.js": "void 0",
		"assets/static.js":               "void 0",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	for _, resource := range []struct {
		path, mediaType, cacheControl string
	}{
		{"/", "text/html", "no-cache"},
		{"/manifest.webmanifest", "application/manifest+json", "no-cache"},
		{"/service-worker.js", "text/javascript", "no-cache"},
		{"/assets/versioned/index-hash.js", "", "public, max-age=31536000, immutable"},
		{"/assets/static.js", "", "no-cache"},
	} {
		t.Run(resource.path, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(method, resource.path, nil))
				if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != resource.cacheControl {
					t.Errorf("%s: status %d, Cache-Control %q", method, response.Code, response.Header().Get("Cache-Control"))
				}
				if resource.mediaType != "" {
					mediaType, _, err := mime.ParseMediaType(response.Header().Get("Content-Type"))
					if err != nil || mediaType != resource.mediaType {
						t.Errorf("%s: Content-Type %q", method, response.Header().Get("Content-Type"))
					}
				}
				if (response.Body.Len() == 0) != (method == http.MethodHead) {
					t.Errorf("%s: body %q", method, response.Body.String())
				}
			}
		})
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/assets/versioned/missing.js", nil))
	if response.Code != http.StatusNotFound || strings.Contains(response.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("missing asset: status %d, Cache-Control %q", response.Code, response.Header().Get("Cache-Control"))
	}
}

func TestPWAContentRevalidation(t *testing.T) {
	root := t.TempDir()
	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	stamp := time.Unix(1_700_000_000, 0)
	for name, route := range map[string]string{"index.html": "/calendar", "manifest.webmanifest": "/manifest.webmanifest", "service-worker.js": "/service-worker.js"} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(root, name)
			write := func(content string, modified time.Time) {
				t.Helper()
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(file, modified, modified); err != nil {
					t.Fatal(err)
				}
			}
			get := func(etag string) *httptest.ResponseRecorder {
				request := httptest.NewRequest(http.MethodGet, route, nil)
				request.Header.Set("If-Modified-Since", stamp.UTC().Format(http.TimeFormat))
				if etag != "" {
					request.Header.Set("If-None-Match", etag)
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				return response
			}
			write("original", stamp)
			original := get("")
			etag := original.Header().Get("ETag")
			if original.Code != http.StatusOK || etag == "" || get(etag).Code != http.StatusNotModified {
				t.Fatalf("original: status %d, ETag %q", original.Code, etag)
			}
			write("updated", stamp)
			updated := get(etag)
			if updated.Code != http.StatusOK || updated.Header().Get("ETag") == etag || updated.Body.String() != "updated" {
				t.Fatalf("updated: status %d, ETag %q, body %q", updated.Code, updated.Header().Get("ETag"), updated.Body.String())
			}
			write("original", stamp.Add(-time.Hour))
			rolledBack := get(updated.Header().Get("ETag"))
			if rolledBack.Code != http.StatusOK || rolledBack.Header().Get("ETag") != etag || rolledBack.Body.String() != "original" {
				t.Fatalf("rolled back: status %d, ETag %q, body %q", rolledBack.Code, rolledBack.Header().Get("ETag"), rolledBack.Body.String())
			}
		})
	}
}
