package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"clara/internal/apipath"
	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/billing"
	"clara/internal/blob"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/swagger"
	"clara/pkg/appwire"
	"clara/pkg/util/weborigin"
	"clara/web"

	"connectrpc.com/connect"
	"github.com/labstack/echo/v5"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const healthPath = "/health"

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
	var transferOrigins []string
	if s.Blobs != nil {
		transferOrigins = s.Blobs.TransferOrigins()
	}
	configureHTTPMiddleware(app, transferOrigins...)

	api := app.Group(apipath.Prefix)
	api.POST(billing.NotifyPath, echo.WrapHandler(http.HandlerFunc(s.notifyPayment)))
	registerGet(api, "/html-preview", http.HandlerFunc(serveHTMLPreview))
	api.Match([]string{http.MethodGet, http.MethodHead}, healthPath, func(c *echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		c.Response().Header().Set("X-Clara-Status", "ok")
		return c.NoContent(http.StatusNoContent)
	})
	api.GET("/asr/live", echo.WrapHandler(http.HandlerFunc(s.dictate)))
	api.GET("/desktop/status", func(c *echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.JSON(http.StatusOK, map[string]int{"version": appwire.DesktopVersion})
	})
	api.POST("/desktop/authorize", echo.WrapHandler(http.HandlerFunc(s.DesktopAuthorize)))
	api.POST("/desktop/device/code", echo.WrapHandler(http.HandlerFunc(s.StartDeviceGrant)))
	api.POST("/desktop/device/authorize", echo.WrapHandler(http.HandlerFunc(s.DecideDeviceGrant)))
	api.POST("/desktop/token", echo.WrapHandler(http.HandlerFunc(s.DesktopToken)))
	api.POST("/desktop/logout", echo.WrapHandler(http.HandlerFunc(s.DesktopLogout)))
	if s.Containers != nil {
		api.GET("/containers/connect", echo.WrapHandler(http.HandlerFunc(s.Containers.Connect)))
		api.Match([]string{"GET", "POST"}, "/containers/transfer", echo.WrapHandler(withWebOrigin(withSecurityAudit(s.libraryAuth(s.containerTransfer)))))
	}
	api.GET("/desktop/connect", echo.WrapHandler(http.HandlerFunc(s.connectDesktop)))
	api.Match([]string{http.MethodGet, http.MethodPost}, "/desktop/tools", echo.WrapHandler(http.HandlerFunc(s.desktopTools)))
	api.GET("/desktop/models", echo.WrapHandler(http.HandlerFunc(s.desktopModels)))
	api.POST("/desktop/responses", echo.WrapHandler(http.HandlerFunc(s.desktopModels)))
	nostr := api.Group("/nostr")
	nostr.POST("/login", echo.WrapHandler(http.HandlerFunc(s.nostrLogin)))
	nostr.POST("/link/begin", echo.WrapHandler(s.beginNostrAction(auth.NostrLink)))
	nostr.POST("/link", echo.WrapHandler(s.finishNostrAction(auth.NostrLink)))
	nostr.POST("/reauth/begin", echo.WrapHandler(s.beginNostrAction(auth.NostrReauth)))
	nostr.POST("/reauth", echo.WrapHandler(s.finishNostrAction(auth.NostrReauth)))
	nostr.POST("/unlink", echo.WrapHandler(http.HandlerFunc(s.unlinkNostr)))
	options := []connect.HandlerOption{
		connect.WithReadMaxBytes(1 << 20),
		connect.WithConditionalHandlerOptions(func(spec connect.Spec) []connect.HandlerOption {
			// Apply the handlers' decoded limits without counting paths, inline
			// references, JSON escaping or duplicated drafts from older clients.
			switch spec.Procedure {
			case cloudv1connect.CloudServiceDeleteFilesProcedure, cloudv1connect.CloudServiceRecognizeSpeechProcedure, cloudv1connect.CloudServiceAddAutomationMessageProcedure,
				cloudv1connect.CloudServiceSendMessageProcedure, cloudv1connect.CloudServiceSendClaraMessageProcedure,
				cloudv1connect.CloudServiceRegenerateReplyProcedure, cloudv1connect.CloudServiceAnswerQuestionProcedure,
				cloudv1connect.CloudServiceSearchMessagesProcedure, cloudv1connect.CloudServicePutSidebarGroupProcedure,
				cloudv1connect.CloudServicePutTickSubscriptionProcedure,
				cloudv1connect.PagesServiceSearchPagesProcedure, cloudv1connect.PagesServiceCreatePageProcedure,
				cloudv1connect.PagesServiceApplyPageStepsProcedure:
				return []connect.HandlerOption{connect.WithReadMaxBytes(0)}
			}
			return nil
		}),
		connect.WithInterceptors(rpcLog{logger}),
	}
	prefix, handler := cloudv1connect.NewCloudServiceHandler(s, options...)
	registerRPC(api, prefix, withWebOrigin(withSecurityAudit(handler)), v1.File_cloud_v1_cloud_proto.Services().ByName("CloudService"))
	prefix, handler = cloudv1connect.NewPagesServiceHandler(s, options...)
	registerRPC(api, prefix, handler, v1.File_cloud_v1_pages_proto.Services().ByName("PagesService"))
	prefix, handler = cloudv1connect.NewAccountStorageServiceHandler(s, options...)
	registerRPC(api, prefix, handler, v1.File_cloud_v1_account_storage_proto.Services().ByName("AccountStorageService"))
	prefix, handler = cloudv1connect.NewSharingServiceHandler(s, options...)
	registerRPC(api, prefix, handler, v1.File_cloud_v1_sharing_proto.Services().ByName("SharingService"))
	prefix, handler = cloudv1connect.NewCalendarServiceHandler(s, options...)
	registerRPC(api, prefix, handler, v1.File_cloud_v1_calendar_proto.Services().ByName("CalendarService"))
	api.Match([]string{http.MethodGet, http.MethodHead}, "/rpc/swagger", appendTrailingSlash)
	registerGet(api, "/rpc/swagger/*", http.StripPrefix(apipath.Prefix+"/rpc/swagger", swagger.Handler()))
	api.Any("/files", echo.WrapHandler(http.HandlerFunc(s.files)))
	api.POST("/transfers/uploads", echo.WrapHandler(s.libraryAuth(s.prepareTransferUpload)))
	api.GET("/library/references", echo.WrapHandler(s.libraryAuth(s.chatFileReferences)))
	api.Match([]string{http.MethodPut, http.MethodDelete}, "/transfers/conversation-upload", echo.WrapHandler(s.libraryAuth(s.conversationUpload)))
	api.POST("/transfers/uploads/:id/progress", echo.WrapHandler(s.libraryAuth(s.transferUploadProgress)))
	api.GET("/transfers/uploads/:id/status", echo.WrapHandler(s.libraryAuth(s.transferUploadStatus)))
	api.POST("/transfers/uploads/:id/complete", echo.WrapHandler(s.libraryAuth(s.completeTransferUpload)))
	api.POST("/transfers/downloads", echo.WrapHandler(s.libraryAuth(s.prepareTransferDownload)))
	api.POST("/automations/:id/inbox", echo.WrapHandler(http.HandlerFunc(s.automationInbox)))
	s.libraryRoutes(api)

	api.Match([]string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPost, http.MethodDelete}, "/storage/shared/:id", s.sharedStorageFile)
	registerGet(api, "/library/download/:ticket", http.HandlerFunc(s.ticketDownload))
	registerGet(api, "/admin/request-logs/export/:ticket", http.HandlerFunc(s.downloadRequestLogs))
	api.POST("/admin/backup/export", echo.WrapHandler(http.HandlerFunc(s.exportBackup)))
	api.POST("/admin/backup/preview", echo.WrapHandler(withWebOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.uploadBackup(w, r, false)
	}))))
	api.POST("/admin/backup/import", echo.WrapHandler(withWebOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.uploadBackup(w, r, true)
	}))))
	if s.OIDC != nil {
		api.Any("/oidc/*", echo.WrapHandler(s.OIDC))
		api.Any("/oidc", appendTrailingSlash)
	}
	if s.Relay != nil {
		api.Any("/v1/*", echo.WrapHandler(http.StripPrefix(apipath.Prefix, s.Relay)))
		api.Any("/v1", appendTrailingSlash)
	}
	root := web.Assets()
	if cfg.WebRoot != "" {
		root = os.DirFS(cfg.WebRoot)
	}
	registerGet(app, "/.well-known/change-password", http.RedirectHandler(web.ChangePasswordPath(), http.StatusTemporaryRedirect))
	assets := http.FileServerFS(root)
	registerGet(app, "/assets/*", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cacheControl := "no-cache"
		if strings.HasPrefix(r.URL.Path, "/assets/versioned/") {
			if info, err := fs.Stat(root, strings.TrimPrefix(r.URL.Path, "/")); err == nil && info.Mode().IsRegular() {
				cacheControl = "public, max-age=31536000, immutable"
			}
		}
		w.Header().Set("Cache-Control", cacheControl)
		assets.ServeHTTP(w, r)
	}))
	app.Match([]string{http.MethodGet, http.MethodHead}, "/assets", appendTrailingSlash)
	for name, contentType := range map[string]string{
		"manifest.webmanifest": "application/manifest+json",
		"service-worker.js":    "text/javascript; charset=utf-8",
	} {
		registerGet(app, "/"+name, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			content, err := fs.ReadFile(root, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			serveWebContent(w, r, contentType, content)
		}))
	}
	serveFacePreview := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, err := fs.ReadFile(root, "face-preview.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		serveWebContent(w, r, "text/html; charset=utf-8", content)
	})
	registerGet(app, "/debug/clara-face", serveFacePreview)
	registerGet(app, "/debug/clara-face/", serveFacePreview)
	serveApp := func(c *echo.Context) error {
		w, r := c.Response(), c.Request()
		query := r.URL.Query()
		for _, id := range []string{c.Param("entryId"), query.Get("file"), query.Get("folder")} {
			if id != "" && !blob.ValidFileID(id) {
				return echo.ErrNotFound
			}
		}
		content, err := fs.ReadFile(root, "index.html")
		if err != nil {
			w.Header().Set("Cache-Control", "no-cache")
			apperror.WriteHTTP(w, http.StatusServiceUnavailable, "web_build_missing", "Run bun run build first")
			return nil
		}
		policy := officePreviewPolicy(w.Header().Get("Content-Security-Policy")) + "; worker-src 'self' blob:"
		if s.Auth.NostrEnabled() {
			policy = nostrSignerPolicy(policy)
		}
		w.Header().Set("Content-Security-Policy", policy)
		serveWebContent(w, r, "text/html; charset=utf-8", content)
		return nil
	}
	for _, route := range web.PageRoutes() {
		app.Match([]string{http.MethodGet, http.MethodHead}, route, serveApp)
		if route != "/" {
			app.Match([]string{http.MethodGet, http.MethodHead}, route+"/", serveApp)
		}
	}
	return app
}

func serveWebContent(w http.ResponseWriter, r *http.Request, contentType string, content []byte) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(content)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
}

func officePreviewPolicy(policy string) string {
	policy = strings.Replace(policy, "script-src 'self';", "script-src 'self' 'wasm-unsafe-eval';", 1)
	// EigenPal PPTX 0.6 emits these fixed SVG text attributes for shaping, whitespace, bullets, and RTL.
	return policy + "; style-src-attr 'unsafe-hashes'" +
		" 'sha256-7AUHYtkEqDo0s2GdbjazMqzYFvq2Ls00m2PrioN5SZQ='" +
		" 'sha256-akGRfPV66JHQZhf//s0FQOoEei/SzsKT1JH+ezsk9dI='" +
		" 'sha256-KcQceXp/gd6fdIRCKzyhvdeGgPyFgrzA+cbQ7U1WGm0='" +
		" 'sha256-qYuIDdJXUqBt58H4sJCWtdjo9/oe38XvLoqDPmxO3R0='" +
		" 'sha256-+QwLId+9cORXmQmxoRlzfC4sYZKfGj/mZM7xEFICVhs='"
}

func nostrSignerPolicy(policy string) string {
	const connect = "connect-src 'self'"
	if strings.Contains(policy, connect) {
		return strings.Replace(policy, connect, connect+" wss:", 1)
	}
	return policy + "; " + connect + " wss:"
}

type webOriginKey struct{}

func withSecurityAudit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.AuditSession(r.Context(), r.Header.Get("Authorization"))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func withWebOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), webOriginKey{}, weborigin.FromRequest(r))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func requestWebOrigin(ctx context.Context) string {
	origin, _ := ctx.Value(webOriginKey{}).(string)
	return origin
}

func registerRPC(api *echo.Group, prefix string, handler http.Handler, service protoreflect.ServiceDescriptor) {
	rpc := echo.WrapHandler(http.StripPrefix(apipath.Prefix+"/rpc", handler))
	methods := service.Methods()
	for i := range methods.Len() {
		api.Any("/rpc"+prefix+string(methods.Get(i).Name()), rpc)
	}
	api.Any("/rpc"+prefix+"*", rpc)
	api.Any("/rpc"+strings.TrimSuffix(prefix, "/"), appendTrailingSlash)
}

type routeMatcher interface {
	Match([]string, string, echo.HandlerFunc, ...echo.MiddlewareFunc) echo.Routes
}

func registerGet(routes routeMatcher, route string, handler http.Handler) {
	routes.Match([]string{http.MethodGet, http.MethodHead}, route, echo.WrapHandler(handler))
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
	account, err := s.Auth.AuthenticateSession(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		if !writeNostrAdmissionError(w, err) {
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
		s.serveTransferContent(w, r, content, "application/octet-stream", disposition)
	case http.MethodPut:
		var revision string
		if value := r.Header.Get("If-Match"); value != "" {
			revision, err = parseLibraryRevision(value)
			if err != nil {
				s.transferUploadError(w, r, err)
				return
			}
		}
		result, err := s.Blobs.WriteStream(r.Context(), account.ID, name, r.Body, 0600, true, revision != "" || r.URL.Query().Get("overwrite") == "1", revision)
		if errors.Is(err, blob.ErrVersionConflict) || errors.Is(err, fs.ErrExist) || errors.Is(err, blob.ErrQuota) ||
			errors.Is(err, fs.ErrInvalid) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			s.transferUploadError(w, r, err)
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
		writeTransferUploadComplete(w, result)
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
