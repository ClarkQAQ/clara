package storageapi

import (
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"clara/internal/apperror"
	"clara/internal/selected/account/cloud/api"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/transport"
)

func (s StorageAPI) files(w http.ResponseWriter, r *http.Request) {
	account, err := s.Auth.AuthenticateSession(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		if !accountapi.WriteNostrAdmissionError(w, err) {
			apperror.WriteHTTP(w, http.StatusUnauthorized, "login_required", "Authentication is required")
		}
		return
	}
	name, err := blobPath(r)
	if err != nil {
		apperror.WriteHTTP(w, http.StatusBadRequest, "file_path_invalid", "The file path is invalid")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		content, err := s.Blobs.DownloadMetadata(r.Context(), account.ID, name)
		if errors.Is(err, fs.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			apperror.WriteHTTP(w, http.StatusInternalServerError, "file_read_failed", "The file could not be read")
			return
		}
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)})
		s.ServeTransferContent(w, r, content, "application/octet-stream", disposition)
	case http.MethodPut:
		var revision string
		if value := r.Header.Get("If-Match"); value != "" {
			revision, err = ParseLibraryRevision(value)
			if err != nil {
				s.TransferUploadError(w, r, err)
				return
			}
		}
		r = s.UploadRequest(w, r)
		result, err := s.Blobs.WriteStream(r.Context(), account.ID, name, r.Body, 0600, true, revision != "" || r.URL.Query().Get("overwrite") == "1", revision)
		if err != nil && transport.WriteUploadError(w, r) {
			return
		}
		if errors.Is(err, blob.ErrVersionConflict) || errors.Is(err, fs.ErrExist) || errors.Is(err, blob.ErrQuota) ||
			errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			s.TransferUploadError(w, r, err)
			return
		}
		if errors.Is(err, blob.ErrTreeLimit) {
			apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "file_too_large_or_incomplete", "The file exceeds the size limit or was not uploaded completely")
			return
		}
		if err != nil {
			apperror.WriteHTTP(w, http.StatusConflict, "file_save_failed", "The file could not be saved. Check its name, duplicates, and the account quota")
			return
		}
		WriteTransferUploadComplete(w, result)
	case http.MethodDelete:
		if err := s.Blobs.Remove(r.Context(), account.ID, name, false); err != nil {
			apperror.WriteHTTP(w, http.StatusConflict, "file_delete_failed", "The file could not be deleted")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		apperror.WriteHTTP(w, http.StatusMethodNotAllowed, "method_not_allowed", "The HTTP method is not supported")
	}
}

func blobPath(r *http.Request) (string, error) {
	name := r.URL.Query().Get("path")
	if name == "/" || !strings.HasPrefix(name, "/") {
		return "", fs.ErrInvalid
	}
	return name, nil
}
