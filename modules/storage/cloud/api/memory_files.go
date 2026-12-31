package storageapi

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
)

func (s StorageAPI) importantMemory(w http.ResponseWriter, r *http.Request, account string) {
	s.editLibraryText(w, r, account, s.Blobs.Scope(blob.Memory), blob.MemoryPath)
}

func (s StorageAPI) libraryMemoryEntry(w http.ResponseWriter, r *http.Request, account string) {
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
			if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
				s.LibraryError(w, r, blob.ErrTreeLimit)
			} else {
				s.LibraryError(w, r, fs.ErrInvalid)
			}
			return
		}
		if decoder.Decode(new(any)) != io.EOF {
			s.LibraryError(w, r, fs.ErrInvalid)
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
			revision, parseErr := ParseLibraryRevision(match)
			if parseErr != nil {
				s.LibraryError(w, r, parseErr)
				return
			}
			document, err = s.Blobs.SaveLibraryMemory(ctx, account, id, revision, input.LibraryMemoryFields)
		}
	}
	if err != nil {
		s.LibraryError(w, r, err)
		return
	}
	w.Header().Set("ETag", `"`+document.Revision+`"`)
	endpoint.WriteJSON(w, status, document)
}

func (s StorageAPI) projectInstructionsFile(w http.ResponseWriter, r *http.Request, account string) {
	project := r.URL.Query().Get("project")
	name, err := blob.ProjectInstructionsFile(r.Context(), s.Auth.DB.Client, account, project)
	if err != nil {
		if ent.IsNotFound(err) {
			http.NotFound(w, r)
		} else {
			s.LibraryError(w, r, err)
		}
		return
	}
	s.editLibraryText(w, r.WithContext(blob.WithProjectInstructions(r.Context(), project, name)), account, s.Blobs.Scope(blob.Space), name)
}

func (s StorageAPI) editLibraryText(w http.ResponseWriter, r *http.Request, account string, store *blob.ScopedStore, name string) {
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
			s.LibraryError(w, r, err)
			return
		}
		s.ServeTransferContent(w, r, content, "text/plain; charset=utf-8", "")
	case http.MethodPut:
		var revision string
		var err error
		if supplied := r.Header.Get("If-Match"); supplied != "" {
			revision, err = ParseLibraryRevision(supplied)
			if err != nil {
				s.LibraryError(w, r, err)
				return
			}
		}
		r = s.UploadRequest(w, r)
		revision, err = store.WriteStream(r.Context(), account, name, r.Body, 0600, false, true, revision)
		if errors.Is(err, blob.ErrVersionConflict) {
			apperror.WriteHTTP(w, http.StatusPreconditionFailed, "document_conflict", "The document has changed. Reload it before saving")
			return
		}
		if err != nil {
			s.LibraryError(w, r, err)
			return
		}
		w.Header().Set("ETag", `"`+revision+`"`)
		w.WriteHeader(http.StatusNoContent)
	default:
		libraryMethod(w, "GET, HEAD, PUT")
	}
}
