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
	"clara/pkg/util/id"
)

func TestAppPageRouting(t *testing.T) {
	const shell = "<!doctype html><title>test app shell</title>"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(shell), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	entryID := id.New("libfile")
	for _, path := range []string{"/", "/reminders/calendar?view=month", "/reminders/calendar/", "/reminders", "/reminders/",
		"/admin/tool-channels", "/admin/settings", "/admin/limits", "/admin/diagnostics", "/admin/backup",
		"/settings", "/settings/account/", "/settings/security", "/settings/security/password", "/settings/security/api-key", "/settings/redemptions",
		"/share", "/share/", "/spaces/shared", "/spaces/shared/" + entryID + "/", "/spaces?file=" + entryID, "/spaces?folder=" + entryID, "/spaces/trash", "/spaces/search", "/pages/notes.2/"} {
		t.Run(path, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), method, path, nil))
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
	for _, path := range []string{"/calendar", "/calendar/reminders", "/reminders/calendar/extra", "/reminders/extra", "/admin/unknown", "/settings/unknown", "/spaces/team/notes", "/api/calendar", "/assets/missing.js", "/spaces/shared/102/", "/spaces?file=102", "/spaces?folder=102"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", path, response.Code)
		}
	}
}

func TestChangePasswordRedirect(t *testing.T) {
	const entry = "/.well-known/change-password"
	handler := (&Server{}).Handler(config.Env{})
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, path := range []string{entry, entry + "?file=123"} {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), method, path, nil))
			if response.Code != http.StatusTemporaryRedirect || response.Header().Get("Location") != "/settings/security/password" {
				t.Errorf("%s %s: status %d, Location %q", method, path, response.Code, response.Header().Get("Location"))
			}
			if method == http.MethodHead && response.Body.Len() != 0 {
				t.Errorf("HEAD %s: unexpected body %q", path, response.Body.String())
			}
		}
	}
	for _, path := range []string{"/.well-known/resource-that-should-not-exist-whose-status-code-should-not-be-200", entry + "/extra", "/api" + entry} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", path, response.Code)
		}
	}
}

func TestHTMLPreviewPage(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("app shell"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	request := func(method, path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), method, path, nil))
		return response
	}
	const route = "/api/html-preview"
	preview := request(http.MethodGet, route)
	if preview.Code != http.StatusOK || preview.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		!strings.Contains(preview.Body.String(), "clara-preview-ready") {
		t.Fatalf("GET: status %d, headers %v, body %q", preview.Code, preview.Header(), preview.Body.String())
	}
	policy := preview.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"frame-ancestors 'self'", "script-src 'self' 'unsafe-inline' https:", "style-src 'self' 'unsafe-inline' https:"} {
		if !strings.Contains(policy, directive) {
			t.Errorf("missing %q in preview policy %q", directive, policy)
		}
	}
	head := request(http.MethodHead, route)
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Security-Policy") != policy {
		t.Errorf("HEAD: status %d, headers %v, body %q", head.Code, head.Header(), head.Body.String())
	}
	app := request(http.MethodGet, "/")
	appPolicy := app.Header().Get("Content-Security-Policy")
	if strings.Contains(appPolicy, "'unsafe-inline'") || !strings.Contains(appPolicy, "frame-ancestors 'none'") {
		t.Errorf("unexpected app policy %q", appPolicy)
	}
}

func TestFacePreviewPageRouting(t *testing.T) {
	const preview = "<!doctype html><title>Clara face preview</title>"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("app shell"), 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "face-preview.html")
	if err := os.WriteFile(file, []byte(preview), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	for _, path := range []string{"/debug/clara-face", "/debug/clara-face/?mode=still"} {
		t.Run(path, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
			etag := response.Header().Get("ETag")
			if response.Code != http.StatusOK || response.Body.String() != preview || etag == "" ||
				response.Header().Get("Content-Type") != "text/html; charset=utf-8" || response.Header().Get("Cache-Control") != "no-cache" {
				t.Fatalf("GET: status %d, headers %v, body %q", response.Code, response.Header(), response.Body.String())
			}

			head := httptest.NewRecorder()
			handler.ServeHTTP(head, httptest.NewRequestWithContext(t.Context(), http.MethodHead, path, nil))
			if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("ETag") != etag {
				t.Fatalf("HEAD: status %d, headers %v, body %q", head.Code, head.Header(), head.Body.String())
			}

			conditional := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
			conditional.Header.Set("If-None-Match", etag)
			cached := httptest.NewRecorder()
			handler.ServeHTTP(cached, conditional)
			if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 {
				t.Fatalf("conditional GET: status %d, body %q", cached.Code, cached.Body.String())
			}
		})
	}
	alias := httptest.NewRecorder()
	handler.ServeHTTP(alias, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/face-preview.html", nil))
	if alias.Code != http.StatusNotFound {
		t.Fatalf("GET /face-preview.html: status %d, want 404", alias.Code)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/debug/clara-face", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("GET with missing preview: status %d, want 404", missing.Code)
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
				handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), method, resource.path, nil))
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
	handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/versioned/missing.js", nil))
	if response.Code != http.StatusNotFound || strings.Contains(response.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("missing asset: status %d, Cache-Control %q", response.Code, response.Header().Get("Cache-Control"))
	}
}

func TestPWAContentRevalidation(t *testing.T) {
	root := t.TempDir()
	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	stamp := time.Unix(1_700_000_000, 0)
	for name, route := range map[string]string{"index.html": "/reminders/calendar", "manifest.webmanifest": "/manifest.webmanifest", "service-worker.js": "/service-worker.js"} {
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
				request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, route, nil)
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
