package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/config"
)

func TestSwaggerRoutes(t *testing.T) {
	handler := (&Server{}).Handler(config.Env{WebRoot: t.TempDir()})
	tests := []struct {
		path, mediaType string
		docsPage        bool
	}{
		{"/api/rpc/swagger/", "text/html", true},
		{"/api/rpc/swagger/api.json", "application/json", false},
		{"/api/rpc/swagger/docs.css", "text/css", false},
		{"/api/rpc/swagger/docs.js", "text/javascript", false},
		{"/api/rpc/swagger/rapidoc-min.js", "text/javascript", false},
	}
	for _, test := range tests {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			t.Run(method+" "+test.path, func(t *testing.T) {
				result := httptest.NewRecorder()
				handler.ServeHTTP(result, httptest.NewRequestWithContext(t.Context(), method, test.path, nil))
				if result.Code != http.StatusOK || !strings.HasPrefix(result.Header().Get("Content-Type"), test.mediaType) {
					t.Fatalf("status=%d, headers=%v", result.Code, result.Header())
				}
				if (result.Body.Len() == 0) != (method == http.MethodHead) {
					t.Fatalf("body length=%d", result.Body.Len())
				}
				policy := result.Header().Get("Content-Security-Policy")
				if !strings.Contains(policy, "script-src 'self';") || strings.Contains(policy, "style-src 'self' 'unsafe-inline';") != test.docsPage {
					t.Fatalf("content security policy=%q", policy)
				}
			})
		}
	}

	redirect := httptest.NewRecorder()
	handler.ServeHTTP(redirect, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/rpc/swagger?view=compact", nil))
	if redirect.Code != http.StatusTemporaryRedirect || redirect.Header().Get("Location") != "/api/rpc/swagger/?view=compact" {
		t.Fatalf("redirect status=%d, headers=%v", redirect.Code, redirect.Header())
	}
	unknown := httptest.NewRecorder()
	handler.ServeHTTP(unknown, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/rpc/swagger/missing", nil))
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("missing asset status=%d", unknown.Code)
	}
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/rpc/swagger/api.json", nil))
	if post.Code != http.StatusMethodNotAllowed || post.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST status=%d, headers=%v", post.Code, post.Header())
	}
}
