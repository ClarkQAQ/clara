package server

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"

	"clara-cloud/internal/blob"
)

func (s *Server) manageIndex(w http.ResponseWriter, r *http.Request, account string) {
	args := r.URL.Query()
	name := args.Get("path")
	store := s.Blobs.Scope(blob.Index)
	switch r.Method {
	case http.MethodGet:
		if name == "" {
			name = "/"
		}
		page, err := store.SearchIndex(r.Context(), account, name, args.Get("term"), args.Get("cursor"))
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		libraryJSON(w, http.StatusOK, page)
	case http.MethodPost:
		if err := store.Mkdir(r.Context(), account, name, 0755, false); err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		libraryMethod(w, "GET, POST")
	}
}

func (s *Server) indexFile(w http.ResponseWriter, r *http.Request, account string) {
	args := r.URL.Query()
	name, err := blob.Clean(args.Get("path"))
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	if name == "/" {
		s.libraryError(w, r, fs.ErrPermission)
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
				http.Error(w, "请重新加载文档后保存", http.StatusPreconditionRequired)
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
			http.Error(w, "文档已更新，请重新加载后再保存", http.StatusPreconditionFailed)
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
		if err := store.Remove(ctx, account, name, args.Get("recursive") == "1"); err != nil {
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
