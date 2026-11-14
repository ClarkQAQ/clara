package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"

	"clara-cloud/internal/blob"
)

func (s *Server) registerIndexRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/library/index", s.libraryAuth(s.manageIndex))
	mux.HandleFunc("/library/index/file", s.libraryAuth(s.indexFile))
}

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
		body, revision, err := store.ReadVersion(ctx, account, name)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Header().Set("ETag", `"`+revision+`"`)
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
		return
	case http.MethodPut:
		body, err := libraryBody(w, r, store.MaxIndexDocumentBytes())
		if err != nil {
			return
		}
		if args.Get("overwrite") == "1" {
			revision := r.Header.Get("If-Match")
			if revision == "" {
				http.Error(w, "请重新加载文档后保存", http.StatusPreconditionRequired)
				return
			}
			if revision, err = parseLibraryRevision(revision); err == nil {
				err = store.WriteIfMatch(ctx, account, name, body, 0600, false, revision)
			}
			if errors.Is(err, blob.ErrVersionConflict) {
				http.Error(w, "文档已更新，请重新加载后再保存", http.StatusPreconditionFailed)
				return
			}
		} else {
			err = store.Write(ctx, account, name, body, 0600, false, false)
		}
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body)))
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
	if len(value) != sha256.Size*2+2 || value[0] != '"' || value[len(value)-1] != '"' {
		return "", fs.ErrInvalid
	}
	revision := value[1 : len(value)-1]
	if _, err := hex.DecodeString(revision); err != nil {
		return "", fs.ErrInvalid
	}
	return revision, nil
}
