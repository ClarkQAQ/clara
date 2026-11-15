package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"clara-cloud/internal/config"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/web"
	"connectrpc.com/connect"
)

func errorType(err error) string { return fmt.Sprintf("%T", err) }

func (s *Server) Handler(cfg config.Env) http.Handler {
	mux := http.NewServeMux()
	prefix, handler := clarav1connect.NewCloudServiceHandler(s, connect.WithReadMaxBytes(1<<20))
	mux.Handle("/rpc"+prefix, http.StripPrefix("/rpc", handler))
	mux.HandleFunc("/files", s.files)
	mux.HandleFunc("POST /automations/{id}/inbox", s.automationInbox)
	s.libraryRoutes(mux)
	mux.HandleFunc("GET /library/download/{ticket}", s.ticketDownload)
	mux.HandleFunc("GET /admin/request-logs/export/{ticket}", s.downloadRequestLogs)
	if s.OIDC != nil {
		mux.Handle("/oidc/", s.OIDC)
	}
	if s.Relay != nil {
		mux.Handle("/v1/", s.Relay)
	}
	var root fs.FS = web.Assets()
	if cfg.WebRoot != "" {
		root = os.DirFS(cfg.WebRoot)
	}
	mux.Handle("GET /assets/", http.FileServerFS(root))
	serveApp := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		if _, err := fs.Stat(root, "index.html"); err != nil {
			http.Error(w, "请先运行 bun run build", http.StatusServiceUnavailable)
			return
		}
		http.ServeFileFS(w, r, root, "index.html")
	}
	for _, route := range []string{"/{$}", "/admin", "/admin/accounts", "/admin/models", "/admin/channels", "/admin/requests", "/admin/feedback", "/admin/audit", "/admin/diagnostics"} {
		mux.HandleFunc("GET "+route, serveApp)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	account, err := s.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		http.Error(w, "需要登录", http.StatusUnauthorized)
		return
	}
	name, err := blobPath(r)
	if err != nil {
		http.Error(w, "文件路径无效", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		entry, err := s.Blobs.Stat(r.Context(), account.ID, name)
		if err != nil || entry.Mode.IsDir() {
			http.NotFound(w, r)
			return
		}
		body, err := s.Blobs.Read(r.Context(), account.ID, name)
		if errors.Is(err, fs.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "无法读取文件", http.StatusInternalServerError)
			return
		}
		serveDownload(w, r, name, entry.Modified, body)
	case http.MethodPut:
		reader := http.MaxBytesReader(w, r.Body, s.Blobs.MaxFileBytes())
		body, err := io.ReadAll(reader)
		if err != nil {
			http.Error(w, "文件超过限制或未完整上传", http.StatusRequestEntityTooLarge)
			return
		}
		err = s.Blobs.Write(r.Context(), account.ID, name, body, 0600, true, r.URL.Query().Get("overwrite") == "1")
		if err != nil {
			http.Error(w, "无法保存文件，请检查文件名、同名文件和账号配额", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		if err := s.Blobs.Remove(r.Context(), account.ID, name, false); err != nil {
			http.Error(w, "无法删除文件", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "方法不受支持", http.StatusMethodNotAllowed)
	}
}

func blobPath(r *http.Request) (string, error) {
	name := r.URL.Query().Get("path")
	if name == "/" || !strings.HasPrefix(name, "/") {
		return "", fs.ErrInvalid
	}
	return name, nil
}

func serveDownload(w http.ResponseWriter, r *http.Request, name string, modified time.Time, body []byte) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, path.Base(name), modified, bytes.NewReader(body))
}
