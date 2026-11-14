package server

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
)

func (s *Server) importantMemory(w http.ResponseWriter, r *http.Request, account string) {
	s.editLibraryText(w, r, account, s.Blobs.Scope(blob.Memory), blob.MemoryPath)
}

func (s *Server) projectInstructionsFile(w http.ResponseWriter, r *http.Request, account string) {
	project := r.URL.Query().Get("project")
	if r.Method == http.MethodPut {
		s.projectInstructions.Lock()
		defer s.projectInstructions.Unlock()
	}
	_, err := s.Auth.DB.For(db.Conversations).Q.OwnedSidebarGroup(r.Context(), query.OwnedSidebarGroupParams{ID: project, AccountID: account})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			s.libraryError(w, r, err)
		}
		return
	}
	s.editLibraryText(w, r, account, s.Blobs.Scope(blob.ProjectInstructions), blob.ProjectInstructionsFile(project))
}

func (s *Server) editLibraryText(w http.ResponseWriter, r *http.Request, account string, store *blob.ScopedStore, name string) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		body, revision, err := store.ReadVersion(ctx, account, name)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("ETag", fmt.Sprintf(`"%s"`, revision))
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
	case http.MethodPut:
		body, err := libraryBody(w, r, s.Blobs.MaxFileBytes())
		if err != nil {
			return
		}
		if revision := r.Header.Get("If-Match"); revision != "" {
			if revision, err = parseLibraryRevision(revision); err == nil {
				err = store.WriteIfMatch(ctx, account, name, body, 0600, false, revision)
			}
		} else {
			err = store.Write(ctx, account, name, body, 0600, false, true)
		}
		if errors.Is(err, blob.ErrVersionConflict) {
			http.Error(w, "文档已更新，请重新加载后再保存", http.StatusPreconditionFailed)
			return
		}
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body)))
		w.WriteHeader(http.StatusNoContent)
	default:
		libraryMethod(w, "GET, HEAD, PUT")
	}
}
