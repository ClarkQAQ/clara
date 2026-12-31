package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"clara/internal/apipath"
	"clara/internal/logging"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

func configureHTTPMiddleware(app *echo.Echo, transferOrigins ...string) {
	app.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Request().Header.Del(echo.HeaderXRequestID)
			return next(c)
		}
	})
	app.Use(middleware.RequestIDWithConfig(middleware.RequestIDConfig{
		RequestIDHandler: func(c *echo.Context, id string) {
			r := c.Request()
			c.SetRequest(r.WithContext(logging.WithRequestID(r.Context(), id)))
		},
	}))
	app.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogLatency:     true,
		LogMethod:      true,
		LogRoutePath:   true,
		LogRequestID:   true,
		LogStatus:      true,
		LogValuesFunc:  logHTTPRequest,
		BeforeNextFunc: logWebSocketOpening,
	}))
	app.Use(middleware.RecoverWithConfig(middleware.RecoverConfig{DisableStackAll: true}))
	policy := "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"
	if len(transferOrigins) > 0 {
		policy += "; connect-src 'self' " + strings.Join(transferOrigins, " ")
	}
	app.Use(middleware.SecureWithConfig(middleware.SecureConfig{
		ContentTypeNosniff:    "nosniff",
		ReferrerPolicy:        "no-referrer",
		ContentSecurityPolicy: policy,
	}))
	app.Use(compatibleHTTPPath)
}

func logWebSocketOpening(c *echo.Context) {
	r := c.Request()
	if c.Path() == apipath.Prefix+"/v1/*" && r.URL.Path == apipath.Prefix+"/v1/responses" && r.Method == http.MethodGet && strings.EqualFold(r.Header.Get(echo.HeaderUpgrade), "websocket") {
		c.Logger().DebugContext(r.Context(), "websocket request started", "route", c.Path(), "request_id", logging.RequestID(r.Context()))
	}
}

func logHTTPRequest(c *echo.Context, values middleware.RequestLoggerValues) error {
	level := slog.LevelInfo
	var recovered *middleware.PanicStackError
	panicked := errors.As(values.Error, &recovered)
	if panicked {
		if response, _ := echo.UnwrapResponse(c.Response()); response == nil || !response.Committed {
			values.Status = http.StatusInternalServerError
		}
	}
	attrs := []slog.Attr{
		slog.String("request_id", values.RequestID),
		slog.String("method", values.Method),
		slog.String("route", values.RoutePath),
		slog.Int("status", values.Status),
		slog.Duration("latency", values.Latency),
	}
	switch {
	case panicked:
		level = slog.LevelError
		attrs = append(attrs, slog.String("error_type", endpoint.ErrorType(recovered.Err)), slog.String("stack", string(recovered.Stack)))
	case values.Status >= http.StatusInternalServerError:
		level = slog.LevelError
		if values.Error != nil {
			attrs = append(attrs, slog.String("error_type", endpoint.ErrorType(values.Error)))
		}
	case (values.RoutePath == "/assets/*" || values.RoutePath == apipath.Prefix+healthPath) && values.Status < http.StatusBadRequest:
		level = slog.LevelDebug
	}
	c.Logger().LogAttrs(c.Request().Context(), level, "http request completed", attrs...)
	return nil
}

func httpErrorHandler(c *echo.Context, err error) {
	response, status := echo.ResolveResponseStatus(c.Response(), err)
	var recovered *middleware.PanicStackError
	panicked := errors.As(err, &recovered)
	if response != nil && response.Committed {
		if panicked {
			panic(http.ErrAbortHandler)
		}
		return
	}
	if panicked {
		status = http.StatusInternalServerError
	}
	if status == http.StatusNotFound {
		http.NotFound(c.Response(), c.Request())
		return
	}
	http.Error(c.Response(), http.StatusText(status), status)
}

type rpcLog struct{ logger *slog.Logger }

func (l rpcLog) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		start := time.Now()
		res, err := next(ctx, req)
		l.complete(ctx, req.Spec(), req.Peer(), start, err)
		return res, err
	}
}

func (l rpcLog) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (l rpcLog) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		start := time.Now()
		l.logger.DebugContext(ctx, "connect stream started", "procedure", conn.Spec().Procedure, "request_id", logging.RequestID(ctx))
		err := next(ctx, conn)
		l.complete(ctx, conn.Spec(), conn.Peer(), start, err)
		return err
	}
}

func (l rpcLog) complete(ctx context.Context, spec connect.Spec, peer connect.Peer, start time.Time, err error) {
	level := slog.LevelDebug
	status := "ok"
	if err != nil {
		code := connect.CodeOf(err)
		if code == connect.CodeUnknown {
			switch {
			case errors.Is(err, context.Canceled):
				code = connect.CodeCanceled
			case errors.Is(err, context.DeadlineExceeded):
				code = connect.CodeDeadlineExceeded
			}
		}
		status = code.String()
		switch code {
		case connect.CodeInternal, connect.CodeUnknown, connect.CodeDataLoss:
			level = slog.LevelError
		case connect.CodeCanceled:
		default:
			level = slog.LevelInfo
		}
	}
	l.logger.LogAttrs(ctx, level, "connect request completed",
		slog.String("request_id", logging.RequestID(ctx)),
		slog.String("procedure", spec.Procedure),
		slog.String("protocol", peer.Protocol),
		slog.String("stream_type", spec.StreamType.String()),
		slog.String("code", status),
		slog.Duration("latency", time.Since(start)),
	)
}
