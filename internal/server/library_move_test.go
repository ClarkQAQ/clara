package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"clara/internal/apperror"
	"clara/internal/selected/storage/cloud"
)

func TestLibraryMoveHTTP(t *testing.T) {
	f := testLibrary(t, 0)
	ctx := t.Context()
	for _, name := range []string{"/source/a.txt", "/source/b.txt", "/target/b.txt"} {
		if err := f.app.Blobs.Write(ctx, "one", name, []byte(name), 0644, true, false); err != nil {
			t.Fatal(err)
		}
	}
	locate := func(name string) blob.LibraryEntry {
		t.Helper()
		entry, err := f.app.Blobs.LocateLibraryEntry(ctx, "one", blob.LibraryLocator{Path: name})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	a := locate("/source/a.txt")
	b := locate("/source/b.txt")
	target := locate("/target")
	route := "/api/library/move"
	body, err := json.Marshal(map[string]any{"ids": []string{a.ID, b.ID}, "parentId": target.ID})
	if err != nil {
		t.Fatal(err)
	}
	f.request(t, "", http.MethodPost, route, body, http.StatusUnauthorized)
	bad := f.request(t, "one", http.MethodPost, route, []byte(`{"ids":["1"]}`), http.StatusBadRequest)
	if code := bad.Header().Get(apperror.HTTPCodeHeader); code != "resource_invalid" {
		t.Fatalf("bad request code = %q", code)
	}
	conflict := f.request(t, "one", http.MethodPost, route, body, http.StatusConflict)
	if code := conflict.Header().Get(apperror.HTTPCodeHeader); code != "resource_exists" {
		t.Fatalf("conflict code = %q", code)
	}
	if got := locate(a.Path); got.ID != a.ID {
		t.Fatalf("failed batch changed its first entry: %+v", got)
	}
	if err := f.app.Blobs.RemoveLibraryNode(ctx, "one", locate("/target/b.txt").ID); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, "one", http.MethodPost, route, body, http.StatusNoContent)
	if response.Body.Len() != 0 {
		t.Fatalf("success response body = %q", response.Body)
	}
	if got := locate("/target/a.txt"); got.ID != a.ID || got.ParentID != target.ID {
		t.Errorf("moved first entry: %+v", got)
	}
	if got := locate("/target/b.txt"); got.ID != b.ID || got.ParentID != target.ID {
		t.Errorf("moved second entry: %+v", got)
	}
}
