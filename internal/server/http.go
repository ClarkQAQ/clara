package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"clara-cloud/internal/config"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/internal/swagger"
	"clara-cloud/web"
	"connectrpc.com/connect"
	"github.com/labstack/echo/v5"
)

func errorType(err error) string { return fmt.Sprintf("%T", err) }

func (s *Server) Handler(cfg config.Env) http.Handler {
	logger := s.Log
	if logger == nil {
		logger = slog.Default()
	}
	app := echo.NewWithConfig(echo.Config{
		Logger:           logger,
		HTTPErrorHandler: httpErrorHandler,
		Router: echo.NewRouter(echo.RouterConfig{
			UnescapePathParamValues: true,
			MethodNotAllowedHandler: methodNotAllowed,
			OptionsMethodHandler:    methodNotAllowed,
		}),
	})
	configureHTTPMiddleware(app)

	prefix, handler := clarav1connect.NewCloudServiceHandler(s, connect.WithReadMaxBytes(1<<20), connect.WithInterceptors(rpcLog{logger}))
	rpc := echo.WrapHandler(http.StripPrefix("/rpc", handler))
	methods := v1.File_clara_v1_cloud_proto.Services().ByName("CloudService").Methods()
	for i := range methods.Len() {
		app.Any("/rpc"+prefix+string(methods.Get(i).Name()), rpc)
	}
	app.Any("/rpc"+prefix+"*", rpc)
	app.Any("/rpc"+strings.TrimSuffix(prefix, "/"), appendTrailingSlash)
	app.Match([]string{http.MethodGet, http.MethodHead}, "/rpc/swagger", appendTrailingSlash)
	registerGet(app, "/rpc/swagger/*", http.StripPrefix("/rpc/swagger", swagger.Handler()))
	app.Any("/files", echo.WrapHandler(http.HandlerFunc(s.files)))
	app.POST("/automations/:id/inbox", echo.WrapHandler(http.HandlerFunc(s.automationInbox)))
	s.libraryRoutes(app)
	registerGet(app, "/library/download/:ticket", http.HandlerFunc(s.ticketDownload))
	registerGet(app, "/admin/request-logs/export/:ticket", http.HandlerFunc(s.downloadRequestLogs))
	if s.OIDC != nil {
		app.Any("/oidc/*", echo.WrapHandler(s.OIDC))
		app.Any("/oidc", appendTrailingSlash)
	}
	if s.Relay != nil {
		app.Any("/v1/*", echo.WrapHandler(s.Relay))
		app.Any("/v1", appendTrailingSlash)
	}
	var root fs.FS = web.Assets()
	if cfg.WebRoot != "" {
		root = os.DirFS(cfg.WebRoot)
	}
	registerGet(app, "/assets/*", http.FileServerFS(root))
	app.Match([]string{http.MethodGet, http.MethodHead}, "/assets", appendTrailingSlash)
	serveApp := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		if _, err := fs.Stat(root, "index.html"); err != nil {
			http.Error(w, "请先运行 bun run build", http.StatusServiceUnavailable)
			return
		}
		http.ServeFileFS(w, r, root, "index.html")
	}
	for _, route := range []string{"/", "/admin", "/admin/accounts", "/admin/models", "/admin/channels", "/admin/requests", "/admin/feedback", "/admin/audit", "/admin/diagnostics"} {
		registerGet(app, route, http.HandlerFunc(serveApp))
	}
	return app
}

func registerGet(app *echo.Echo, route string, handler http.Handler) {
	app.Match([]string{http.MethodGet, http.MethodHead}, route, echo.WrapHandler(handler))
}

func methodNotAllowed(c *echo.Context) error {
	if allowed, ok := c.Get(echo.ContextKeyHeaderAllow).(string); ok {
		c.Response().Header().Set(echo.HeaderAllow, strings.TrimPrefix(allowed, "OPTIONS, "))
	}
	return echo.ErrMethodNotAllowed
}

func appendTrailingSlash(c *echo.Context) error {
	return redirectHTTPPath(c, c.Request().URL.EscapedPath()+"/")
}

func compatibleHTTPPath(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		r := c.Request()
		if r.RequestURI == "*" {
			if r.ProtoAtLeast(1, 1) {
				c.Response().Header().Set("Connection", "close")
			}
			return c.NoContent(http.StatusBadRequest)
		}
		original := r.URL.EscapedPath()
		if r.Method != http.MethodConnect {
			clean := path.Clean("/" + strings.TrimPrefix(original, "/"))
			if clean != "/" && strings.HasSuffix(original, "/") {
				clean += "/"
			}
			if clean != original {
				return redirectHTTPPath(c, clean)
			}
		}
		// A ticket must occupy one path segment, including when the method does not match.
		if prefix, matched := strings.CutSuffix(c.Path(), ":ticket"); matched {
			ticket := strings.TrimPrefix(original, prefix)
			if ticket == "" || strings.Contains(ticket, "/") {
				c.SetPath("")
				return echo.ErrNotFound
			}
		}
		return next(c)
	}
}

func redirectHTTPPath(c *echo.Context, escaped string) error {
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		return echo.ErrBadRequest
	}
	r := c.Request()
	destination := url.URL{Path: decoded, RawPath: escaped, RawQuery: r.URL.RawQuery}
	http.Redirect(c.Response(), r, destination.String(), http.StatusTemporaryRedirect)
	return nil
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
