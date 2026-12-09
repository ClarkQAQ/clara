package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"clara/internal/apperror"
	"clara/internal/blob"
	"github.com/labstack/echo/v5"
)

func (s *Server) libraryRoutes(api *echo.Group) {
	api.Any("/library/instructions", echo.WrapHandler(s.libraryAuth(s.instructions)))
	api.Any("/library/resident-instructions", echo.WrapHandler(s.libraryAuth(s.residentInstructions)))
	api.Any("/library/memory", echo.WrapHandler(s.libraryAuth(s.importantMemory)))
	api.Any("/library/project-instructions", echo.WrapHandler(s.libraryAuth(s.projectInstructionsFile)))
	api.Any("/library/index", echo.WrapHandler(s.libraryAuth(s.manageIndex)))
	api.Any("/library/index/file", echo.WrapHandler(s.libraryAuth(s.indexFile)))
	s.packRoutes(api)
}

func (s *Server) libraryAuth(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account, err := s.Auth.AuthenticateSession(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			if !writeNostrAdmissionError(w, err) {
				apperror.WriteHTTP(w, http.StatusUnauthorized, "login_required", "Authentication is required")
			}
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		next(w, r, account.ID)
	}
}

func (s *Server) libraryError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		apperror.WriteHTTP(w, http.StatusNotFound, "resource_not_found", "The resource was not found")
	case errors.Is(err, fs.ErrExist):
		apperror.WriteHTTP(w, http.StatusConflict, "resource_exists", "A resource with this name already exists")
	case errors.Is(err, blob.ErrDirectoryNotEmpty):
		apperror.WriteHTTP(w, http.StatusBadRequest, "directory_not_empty", "The folder is not empty")
	case errors.Is(err, fs.ErrPermission):
		apperror.WriteHTTP(w, http.StatusForbidden, "operation_forbidden", "This operation is forbidden")
	case errors.Is(err, fs.ErrInvalid):
		apperror.WriteHTTP(w, http.StatusBadRequest, "resource_invalid", "The resource path or content is invalid")
	case errors.Is(err, blob.ErrTreeLimit):
		apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "resource_too_large", "The resource exceeds its size or item-count limit")
	case errors.Is(err, blob.ErrQuota):
		apperror.WriteHTTP(w, http.StatusInsufficientStorage, "storage_quota_exceeded", "The account storage quota has been exceeded")
	default:
		if s.Log != nil {
			s.Log.ErrorContext(r.Context(), "library request failed", "error_type", errorType(err))
		}
		apperror.WriteHTTP(w, http.StatusInternalServerError, "knowledge_request_failed", "The knowledge space request could not be processed")
	}
}

func libraryJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func libraryMethod(w http.ResponseWriter, methods string) {
	w.Header().Set("Allow", methods)
	apperror.WriteHTTP(w, http.StatusMethodNotAllowed, "method_not_allowed", "The HTTP method is not supported")
}

func (s *Server) instructions(w http.ResponseWriter, r *http.Request, account string) {
	if r.URL.Query().Get("backup") != "1" {
		s.editLibraryText(w, r, account, s.Blobs.Scope(blob.Instructions), blob.InstructionsPath)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		content, err := s.Blobs.Scope(blob.LegacyInstructions).DownloadMetadata(r.Context(), account, blob.InstructionsPath)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		s.serveTransferContent(w, r, content, "text/plain; charset=utf-8", `attachment; filename="AGENTS.legacy.md"`)
	default:
		libraryMethod(w, "GET, HEAD")
	}
}

func (s *Server) residentInstructions(w http.ResponseWriter, r *http.Request, account string) {
	s.editLibraryText(w, r, account, s.Blobs.Scope(blob.ResidentInstructions), blob.InstructionsPath)
}

type stickerEntry struct {
	Path       string `json:"path"`
	Directory  bool   `json:"directory"`
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modifiedAt"`
	Mime       string `json:"mime"`
}

func stickerSummaries(entries []blob.Entry) []stickerEntry {
	result := make([]stickerEntry, 0, len(entries))
	for _, entry := range entries {
		kind := ""
		if !entry.Mode.IsDir() {
			kind, _, _ = mime.ParseMediaType(mime.TypeByExtension(strings.ToLower(path.Ext(entry.Path))))
		}
		result = append(result, stickerEntry{entry.Path, entry.Mode.IsDir(), entry.Size, entry.Modified.UnixMilli(), kind})
	}
	return result
}
