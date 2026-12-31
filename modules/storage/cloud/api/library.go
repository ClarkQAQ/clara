package storageapi

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"

	"clara/internal/apperror"
	"clara/internal/selected/account/cloud/api"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/transport"
	"github.com/labstack/echo/v5"
)

func (s StorageAPI) LibraryRoutes(api *echo.Group) {
	api.Any("/files", echo.WrapHandler(http.HandlerFunc(s.files)))
	api.POST("/transfers/uploads", echo.WrapHandler(s.LibraryAuth(s.PrepareTransferUpload)))
	api.Match([]string{http.MethodPut, http.MethodDelete}, "/transfers/conversation-upload", echo.WrapHandler(s.LibraryAuth(s.ConversationUpload)))
	api.POST("/transfers/uploads/:id/progress", echo.WrapHandler(s.LibraryAuth(s.TransferUploadProgress)))
	api.GET("/transfers/uploads/:id/status", echo.WrapHandler(s.LibraryAuth(s.TransferUploadStatus)))
	api.POST("/transfers/uploads/:id/complete", echo.WrapHandler(s.LibraryAuth(s.CompleteTransferUpload)))
	api.POST("/transfers/downloads", echo.WrapHandler(s.LibraryAuth(s.PrepareTransferDownload)))
	api.Match([]string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPost, http.MethodDelete}, "/storage/shared/:id", s.SharedStorageFile)
	api.Match([]string{http.MethodGet, http.MethodHead}, "/library/download/:ticket", echo.WrapHandler(http.HandlerFunc(s.TicketDownload)))
	api.Any("/library/instructions", echo.WrapHandler(s.LibraryAuth(s.instructions)))
	api.Any("/library/resident-instructions", echo.WrapHandler(s.LibraryAuth(s.residentInstructions)))
	api.Any("/library/memory", echo.WrapHandler(s.LibraryAuth(s.importantMemory)))
	api.Any("/library/project-instructions", echo.WrapHandler(s.LibraryAuth(s.projectInstructionsFile)))
	for _, route := range []struct {
		path    string
		methods []string
		handler func(http.ResponseWriter, *http.Request, string)
	}{
		{"entries", []string{"GET"}, s.libraryEntries},
		{"grid-previews", []string{"POST"}, s.libraryGridPreviews},
		{"thumbnail", []string{"GET"}, s.libraryThumbnail},
		{"entry", []string{"GET", "POST", "PATCH", "DELETE"}, s.libraryEntry},
		{"move", []string{"POST"}, s.libraryMove},
		{"content", []string{"GET", "HEAD", "PUT"}, s.libraryBytes},
		{"archives", []string{"GET", "POST", "PUT"}, s.libraryArchives},
		{"skill/file", []string{"GET", "HEAD"}, s.libraryBytes},
		{"skill", []string{"GET", "PUT", "POST"}, s.librarySkill},
		{"memory/entry", []string{"GET", "PUT", "POST"}, s.libraryMemoryEntry},
		{"favorite", []string{"PUT"}, s.libraryFavorite},
		{"notifications", []string{"GET", "POST"}, s.libraryNotifications},
	} {
		api.Match(route.methods, "/library/"+route.path, echo.WrapHandler(s.LibraryAuth(route.handler)))
	}

}

func (s StorageAPI) LibraryAuth(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account, err := s.Auth.AuthenticateSession(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			if !accountapi.WriteNostrAdmissionError(w, err) {
				apperror.WriteHTTP(w, http.StatusUnauthorized, "login_required", "Authentication is required")
			}
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		next(w, r, account.ID)
	}
}

func (s StorageAPI) LibraryError(w http.ResponseWriter, r *http.Request, err error) {
	if transport.WriteUploadError(w, r) {
		return
	}
	var size *blob.FileSizeError
	switch {
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		return
	case !transport.IsUpload(r) && errors.Is(err, io.ErrUnexpectedEOF):
		apperror.WriteHTTP(w, http.StatusBadRequest, "transfer_interrupted", "The transfer ended before all bytes were received")
	case !transport.IsUpload(r) && (errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)):
		apperror.WriteHTTP(w, http.StatusRequestTimeout, "transfer_timeout", "The file transfer timed out")
	case errors.Is(err, blob.ErrZipSize):
		apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "zip_size_limit", "Archive size limit exceeded")
	case errors.As(err, &size):
		w.Header().Set("Clara-File-Kind", size.Kind)
		w.Header().Set("Clara-File-Limit", strconv.FormatInt(size.Limit, 10))
		apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "file_size_limit", size.Error())
	case errors.Is(err, fs.ErrNotExist):
		apperror.WriteHTTP(w, http.StatusNotFound, "resource_not_found", "The resource was not found")
	case errors.Is(err, blob.ErrVersionConflict):
		apperror.WriteHTTP(w, http.StatusPreconditionFailed, "version_conflict", "The resource has changed")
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
			s.Log.ErrorContext(r.Context(), "library request failed", "error_type", endpoint.ErrorType(err))
		}
		apperror.WriteHTTP(w, http.StatusInternalServerError, "knowledge_request_failed", "The page request could not be processed")
	}
}

func libraryMethod(w http.ResponseWriter, methods string) {
	w.Header().Set("Allow", methods)
	apperror.WriteHTTP(w, http.StatusMethodNotAllowed, "method_not_allowed", "The HTTP method is not supported")
}

func (s StorageAPI) instructions(w http.ResponseWriter, r *http.Request, account string) {
	s.editLibraryText(w, r, account, s.Blobs.Scope(blob.Instructions), blob.InstructionsPath)
}

func (s StorageAPI) residentInstructions(w http.ResponseWriter, r *http.Request, account string) {
	s.editLibraryText(w, r, account, s.Blobs.Scope(blob.ResidentInstructions), blob.InstructionsPath)
}
