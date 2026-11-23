package server

import (
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"clara-cloud/internal/apperror"
	"clara-cloud/internal/blob"
	"github.com/labstack/echo/v5"
	_ "golang.org/x/image/webp"
)

func (s *Server) libraryRoutes(api *echo.Group) {
	api.Any("/library/instructions", echo.WrapHandler(s.libraryAuth(s.instructions)))
	api.Any("/library/resident-instructions", echo.WrapHandler(s.libraryAuth(s.residentInstructions)))
	api.Any("/library/memory", echo.WrapHandler(s.libraryAuth(s.importantMemory)))
	api.Any("/library/project-instructions", echo.WrapHandler(s.libraryAuth(s.projectInstructionsFile)))
	api.Any("/library/index", echo.WrapHandler(s.libraryAuth(s.manageIndex)))
	api.Any("/library/index/file", echo.WrapHandler(s.libraryAuth(s.indexFile)))
	api.Any("/library/skills", echo.WrapHandler(s.libraryAuth(s.manageSkills)))
	registerGet(api, "/library/skills/zip", s.libraryAuth(s.downloadSkills))
	registerGet(api, "/library/stickers", s.libraryAuth(s.listStickers))
	api.Any("/library/stickers/file", echo.WrapHandler(s.libraryAuth(s.stickerFile)))
}

func (s *Server) libraryAuth(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account, err := s.Auth.AuthenticateSession(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			apperror.WriteHTTP(w, http.StatusUnauthorized, "login_required", "Authentication is required")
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

func (s *Server) listStickers(w http.ResponseWriter, r *http.Request, account string) {
	name := r.URL.Query().Get("path")
	if name == "" {
		name = "/"
	}
	entries, err := s.Blobs.Scope(blob.Stickers).List(r.Context(), account, name)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	result := make([]stickerEntry, 0, len(entries))
	for _, entry := range entries {
		kind := ""
		if !entry.Mode.IsDir() {
			kind, _, _ = mime.ParseMediaType(mime.TypeByExtension(strings.ToLower(path.Ext(entry.Path))))
		}
		result = append(result, stickerEntry{entry.Path, entry.Mode.IsDir(), entry.Size, entry.Modified.UnixMilli(), kind})
	}
	libraryJSON(w, http.StatusOK, map[string]any{"files": result})
}

func stickerTypeReader(reader io.Reader) string {
	cfg, format, err := image.DecodeConfig(reader)
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || int64(cfg.Width)*int64(cfg.Height) > 32<<20 {
		return ""
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
		return "image/" + format
	default:
		return ""
	}
}

func (s *Server) stickerFile(w http.ResponseWriter, r *http.Request, account string) {
	args := r.URL.Query()
	name, err := blob.Clean(args.Get("path"))
	if err != nil || name == "/" {
		s.libraryError(w, r, fs.ErrInvalid)
		return
	}
	ctx := r.Context()
	store := s.Blobs.Scope(blob.Stickers)
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		content, err := store.DownloadMetadata(ctx, account, name)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		kind := "application/octet-stream"
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)})
		if args.Get("preview") == "1" {
			reader, err := s.Blobs.OpenDownload(ctx, content)
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
			kind = stickerTypeReader(reader)
			reader.Close()
			disposition = ""
			if kind == "" {
				apperror.WriteHTTP(w, http.StatusUnsupportedMediaType, "sticker_preview_unsupported", "This sticker cannot be previewed")
				return
			}
		}
		s.serveTransferContent(w, r, content, kind, disposition)
		return
	case http.MethodPut:
		staged, err := blob.StageContent(ctx, r.Body, s.Blobs.MaxFileBytes())
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		defer staged.Close()
		reader, err := staged.Open()
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		kind := stickerTypeReader(reader)
		reader.Close()
		if kind == "" {
			apperror.WriteHTTP(w, http.StatusUnsupportedMediaType, "invalid_image", "Upload a valid PNG, JPEG, GIF, or WebP image")
			return
		}
		_, err = store.WriteStaged(ctx, account, name, staged, 0600, false, args.Get("overwrite") == "1", "")
		if errors.Is(err, fs.ErrExist) {
			if info, statErr := store.Stat(ctx, account, name); statErr == nil && info.Mode.IsDir() {
				err = fs.ErrInvalid
			}
		}
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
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
