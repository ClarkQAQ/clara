package server

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"

	"clara-cloud/internal/apperror"
	"clara-cloud/internal/blob"
)

func (s *Server) manageIndex(w http.ResponseWriter, r *http.Request, account string) {
	if r.Method != http.MethodGet {
		libraryMethod(w, "GET")
		return
	}
	args := r.URL.Query()
	name := args.Get("path")
	if name == "" {
		name = "/"
	}
	page, err := s.Blobs.Scope(blob.Index).SearchIndex(r.Context(), account, name, args.Get("term"), args.Get("cursor"))
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	libraryJSON(w, http.StatusOK, page)
}

func (s *Server) indexFile(w http.ResponseWriter, r *http.Request, account string) {
	args := r.URL.Query()
	name, err := blob.CleanIndexDocumentPath(args.Get("path"))
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	ctx := r.Context()
	store := s.Blobs.Scope(blob.Index)
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		content, err := store.DownloadMetadata(ctx, account, name)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		s.serveTransferContent(w, r, content, "text/plain; charset=utf-8", "")
		return
	case http.MethodPut:
		overwrite := args.Get("overwrite") == "1"
		var revision string
		if overwrite {
			supplied := r.Header.Get("If-Match")
			if supplied == "" {
				apperror.WriteHTTP(w, http.StatusPreconditionRequired, "document_revision_required", "Reload the document before saving")
				return
			}
			revision, err = parseLibraryRevision(supplied)
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
		}
		revision, err = store.WriteStream(ctx, account, name, r.Body, 0600, false, overwrite, revision)
		if errors.Is(err, blob.ErrVersionConflict) {
			apperror.WriteHTTP(w, http.StatusPreconditionFailed, "document_conflict", "The document has changed. Reload it before saving")
			return
		}
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("ETag", `"`+revision+`"`)
	case http.MethodPost:
		if err := store.Rename(ctx, account, name, args.Get("to")); err != nil {
			s.libraryError(w, r, err)
			return
		}
	case http.MethodDelete:
		if err := store.Remove(ctx, account, name, false); err != nil {
			s.libraryError(w, r, err)
			return
		}
	default:
		libraryMethod(w, "GET, HEAD, PUT, POST, DELETE")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseLibraryRevision(value string) (string, error) {
	if (len(value) != sha256.Size*2+2 && len(value) != sha512.Size*2+2) || value[0] != '"' || value[len(value)-1] != '"' {
		return "", fs.ErrInvalid
	}
	revision := value[1 : len(value)-1]
	if _, err := hex.DecodeString(revision); err != nil {
		return "", fs.ErrInvalid
	}
	return revision, nil
}
