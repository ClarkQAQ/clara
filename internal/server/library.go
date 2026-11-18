package server

import (
	"bytes"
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
	"unicode/utf8"

	"clara-cloud/internal/blob"
	"github.com/labstack/echo/v5"
	_ "golang.org/x/image/webp"
)

func (s *Server) libraryRoutes(app *echo.Echo) {
	app.Any("/library/instructions", echo.WrapHandler(s.libraryAuth(s.instructions)))
	app.Any("/library/memory", echo.WrapHandler(s.libraryAuth(s.importantMemory)))
	app.Any("/library/project-instructions", echo.WrapHandler(s.libraryAuth(s.projectInstructionsFile)))
	app.Any("/library/index", echo.WrapHandler(s.libraryAuth(s.manageIndex)))
	app.Any("/library/index/file", echo.WrapHandler(s.libraryAuth(s.indexFile)))
	app.Any("/library/skills", echo.WrapHandler(s.libraryAuth(s.manageSkills)))
	registerGet(app, "/library/skills/zip", s.libraryAuth(s.downloadSkills))
	registerGet(app, "/library/stickers", s.libraryAuth(s.listStickers))
	app.Any("/library/stickers/file", echo.WrapHandler(s.libraryAuth(s.stickerFile)))
}

func (s *Server) libraryAuth(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account, err := s.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			http.Error(w, "需要登录", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		next(w, r, account.ID)
	}
}

func (s *Server) libraryError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		http.Error(w, "未找到资源", http.StatusNotFound)
	case errors.Is(err, fs.ErrExist):
		http.Error(w, "同名资源已存在", http.StatusConflict)
	case errors.Is(err, blob.ErrDirectoryNotEmpty):
		http.Error(w, "文件夹不为空", http.StatusBadRequest)
	case errors.Is(err, fs.ErrPermission):
		http.Error(w, "不允许此操作", http.StatusForbidden)
	case errors.Is(err, fs.ErrInvalid):
		http.Error(w, "资源路径或内容无效", http.StatusBadRequest)
	case errors.Is(err, blob.ErrTreeLimit):
		http.Error(w, "资源超过大小或条目数量限制", http.StatusRequestEntityTooLarge)
	case errors.Is(err, blob.ErrQuota):
		http.Error(w, "账户容量不足", http.StatusInsufficientStorage)
	default:
		if s.Log != nil {
			s.Log.ErrorContext(r.Context(), "library request failed", "error_type", errorType(err))
		}
		http.Error(w, "无法处理资料空间请求", http.StatusInternalServerError)
	}
}

func libraryJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func libraryMethod(w http.ResponseWriter, methods string) {
	w.Header().Set("Allow", methods)
	http.Error(w, "方法不受支持", http.StatusMethodNotAllowed)
}

func libraryBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		http.Error(w, "文件超过限制或未完整上传", http.StatusRequestEntityTooLarge)
	}
	return body, err
}

func (s *Server) instructions(w http.ResponseWriter, r *http.Request, account string) {
	backup := r.URL.Query().Get("backup") == "1"
	store := s.Blobs.Scope(blob.Instructions)
	if backup {
		store = s.Blobs.Scope(blob.LegacyInstructions)
	}
	const name = "/AGENTS.md"
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		body, err := store.Read(r.Context(), account, name)
		if err != nil && (backup || !errors.Is(err, fs.ErrNotExist)) {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if backup {
			w.Header().Set("Content-Disposition", `attachment; filename="AGENTS.legacy.md"`)
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
	case http.MethodPut:
		if backup {
			libraryMethod(w, "GET, HEAD")
			return
		}
		body, err := libraryBody(w, r, s.Blobs.MaxFileBytes())
		if err != nil {
			return
		}
		if !utf8.Valid(body) || bytes.IndexByte(body, 0) != -1 {
			http.Error(w, "规则须为 UTF-8 文本", http.StatusBadRequest)
			return
		}
		if err := store.Write(r.Context(), account, name, body, 0600, false, true); err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		libraryMethod(w, "GET, HEAD, PUT")
	}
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

func stickerType(body []byte) string {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(body))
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
		entry, err := store.Stat(ctx, account, name)
		if err != nil || entry.Mode.IsDir() {
			http.NotFound(w, r)
			return
		}
		body, err := store.Read(ctx, account, name)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		if args.Get("preview") == "1" {
			if kind := stickerType(body); kind != "" {
				w.Header().Set("Content-Type", kind)
				http.ServeContent(w, r, path.Base(name), entry.Modified, bytes.NewReader(body))
				return
			}
			http.Error(w, "此贴纸不支持预览", http.StatusUnsupportedMediaType)
			return
		}
		serveDownload(w, r, name, entry.Modified, body)
		return
	case http.MethodPut:
		body, err := libraryBody(w, r, s.Blobs.MaxFileBytes())
		if err != nil {
			return
		}
		if stickerType(body) == "" {
			http.Error(w, "请上传有效的 PNG、JPEG、GIF 或 WebP 图像", http.StatusUnsupportedMediaType)
			return
		}
		err = store.Write(ctx, account, name, body, 0600, false, args.Get("overwrite") == "1")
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
