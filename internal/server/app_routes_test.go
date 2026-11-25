package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"clara-cloud/internal/config"
)

func TestAppPageRouting(t *testing.T) {
	const shell = "<!doctype html><title>test app shell</title>"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(shell), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&Server{}).Handler(config.Env{WebRoot: root})
	for _, path := range []string{"/", "/calendar?view=month", "/calendar/", "/calendar/reminders", "/calendar/reminders/", "/admin/diagnostics", "/spaces/team_01/pages/notes.2/"} {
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
