package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"

	"clara/internal/apperror"
	"clara/internal/blob"
	"clara/internal/db/ent"
)

func (s *Server) importantMemory(w http.ResponseWriter, r *http.Request, account string) {
	s.editLibraryText(w, r, account, s.Blobs.Scope(blob.Memory), blob.MemoryPath)
}

func (s *Server) libraryMemoryEntry(w http.ResponseWriter, r *http.Request, account string) {
	ctx := r.Context()
	id := r.URL.Query().Get("id")
	var document blob.LibraryMemoryDocument
	var err error
	status := http.StatusOK
	switch r.Method {
	case http.MethodGet:
		document, err = s.Blobs.GetLibraryMemory(ctx, account, id)
	case http.MethodPost, http.MethodPut:
		var input struct {
			ParentID string `json:"parentId"`
			blob.LibraryMemoryFields
		}
		limit := 6*s.Blobs.FileLimit("text") + 4096
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				s.libraryError(w, r, blob.ErrTreeLimit)
			} else {
				s.libraryError(w, r, fs.ErrInvalid)
			}
			return
		}
		if decoder.Decode(new(any)) != io.EOF {
			s.libraryError(w, r, fs.ErrInvalid)
			return
		}
		if r.Method == http.MethodPost {
			document, err = s.Blobs.CreateLibraryMemory(ctx, account, input.ParentID, input.LibraryMemoryFields)
			status = http.StatusCreated
		} else {
			match := r.Header.Get("If-Match")
			if match == "" {
				apperror.WriteHTTP(w, http.StatusPreconditionRequired, "document_revision_required", "Reload the document before saving")
				return
			}
			revision, parseErr := parseLibraryRevision(match)
			if parseErr != nil {
				s.libraryError(w, r, parseErr)
				return
			}
			document, err = s.Blobs.SaveLibraryMemory(ctx, account, id, revision, input.LibraryMemoryFields)
		}
	}
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	w.Header().Set("ETag", `"`+document.Revision+`"`)
	libraryJSON(w, status, document)
}

func (s *Server) projectInstructionsFile(w http.ResponseWriter, r *http.Request, account string) {
	project := r.URL.Query().Get("project")
	name, err := blob.ProjectInstructionsFile(r.Context(), s.Auth.DB.Client, account, project)
	if err != nil {
		if ent.IsNotFound(err) {
			http.NotFound(w, r)
		} else {
			s.libraryError(w, r, err)
		}
		return
	}
	s.editLibraryText(w, r.WithContext(blob.WithProjectInstructions(r.Context(), project, name)), account, s.Blobs.Scope(blob.Space), name)
}

func (s *Server) editLibraryText(w http.ResponseWriter, r *http.Request, account string, store *blob.ScopedStore, name string) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		content, err := store.DownloadMetadata(ctx, account, name)
		if errors.Is(err, fs.ErrNotExist) {
			w.Header().Set("ETag", `"`+blob.EmptyRevision+`"`)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "private, no-store")
			w.WriteHeader(http.StatusOK)
			return
		}
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		s.serveTransferContent(w, r, content, "text/plain; charset=utf-8", "")
	case http.MethodPut:
		var revision string
		var err error
		if supplied := r.Header.Get("If-Match"); supplied != "" {
			revision, err = parseLibraryRevision(supplied)
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
		}
		revision, err = store.WriteStream(ctx, account, name, r.Body, 0600, false, true, revision)
		if errors.Is(err, blob.ErrVersionConflict) {
			apperror.WriteHTTP(w, http.StatusPreconditionFailed, "document_conflict", "The document has changed. Reload it before saving")
			return
		}
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("ETag", `"`+revision+`"`)
		w.WriteHeader(http.StatusNoContent)
	default:
		libraryMethod(w, "GET, HEAD, PUT")
	}
}
