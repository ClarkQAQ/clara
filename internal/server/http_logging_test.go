package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/relay"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"clara-cloud/internal/testutil"
	"connectrpc.com/connect"
	"github.com/coder/websocket"
	"github.com/labstack/echo/v5"
)

type httpLogRecord struct {
	Message   string `json:"msg"`
	Level     string `json:"level"`
	RequestID string `json:"request_id"`
	Method    string `json:"method"`
	Route     string `json:"route"`
	Status    int    `json:"status"`
	Procedure string `json:"procedure"`
	Code      string `json:"code"`
	Stack     string `json:"stack"`
}

func readHTTPLog(t *testing.T, output *bytes.Buffer) []httpLogRecord {
	t.Helper()
	decoder := json.NewDecoder(output)
	var records []httpLogRecord
	for {
		var record httpLogRecord
		err := decoder.Decode(&record)
		if err == io.EOF {
			return records
		}
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
}

func TestEchoRoutesAndAccessLogs(t *testing.T) {
	var output bytes.Buffer
	app := &Server{Log: slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index.html", "assets/script.js"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	handler := app.Handler(config.Env{WebRoot: root}).(*echo.Echo)
	handler.GET("/panic", func(*echo.Context) error {
		panic(echo.NewHTTPError(http.StatusForbidden, "private-panic"))
	})
	tests := []struct {
		method, target  string
		status          int
		allow, location string
		route, level    string
	}{
		{http.MethodHead, "/", http.StatusOK, "", "", "/", "INFO"},
		{http.MethodGet, "/assets/script.js", http.StatusOK, "", "", "/assets/*", "DEBUG"},
		{http.MethodGet, "/assets?code=private-query", http.StatusTemporaryRedirect, "", "/assets/?code=private-query", "/assets", "INFO"},
		{http.MethodGet, "/rpc/clara.v1.CloudService", http.StatusTemporaryRedirect, "", "/rpc/clara.v1.CloudService/", "/rpc/clara.v1.CloudService", "INFO"},
		{http.MethodGet, "/rpc/clara.v1.CloudService/private-method", http.StatusNotFound, "", "", "/rpc/clara.v1.CloudService/*", "INFO"},
		{http.MethodGet, "/admin/../admin/models", http.StatusTemporaryRedirect, "", "/admin/models", "", "INFO"},
		{http.MethodOptions, "/admin", http.StatusMethodNotAllowed, "GET, HEAD", "", "/admin", "INFO"},
		{http.MethodGet, "/automations/private-id/inbox", http.StatusMethodNotAllowed, "POST", "", "/automations/:id/inbox", "INFO"},
		{http.MethodGet, "/library/download/private-ticket", http.StatusNotFound, "", "", "/library/download/:ticket", "INFO"},
		{http.MethodGet, "/library/download/private-ticket/extra", http.StatusNotFound, "", "", "", "INFO"},
		{http.MethodPost, "/admin/request-logs/export/private-ticket/extra", http.StatusNotFound, "", "", "", "INFO"},
		{http.MethodPost, "/library/download/private-ticket%2Fextra", http.StatusMethodNotAllowed, "GET, HEAD", "", "/library/download/:ticket", "INFO"},
		{http.MethodGet, "/missing-private-path", http.StatusNotFound, "", "", "", "INFO"},
		{http.MethodGet, "/panic", http.StatusInternalServerError, "", "", "/panic", "ERROR"},
	}
	for _, test := range tests {
		t.Run(test.method+" "+test.target, func(t *testing.T) {
			req := httptest.NewRequest(test.method, test.target, nil)
			req.Header.Set(echo.HeaderXRequestID, "private-untrusted-id")
			req.Header.Set("Authorization", "Bearer private-bearer")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			header := response.Header()
			if response.Code != test.status || header.Get("Allow") != test.allow || header.Get("Location") != test.location {
				t.Fatalf("status=%d, headers=%v", response.Code, header)
			}
			if header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Referrer-Policy") != "no-referrer" || header.Get("Content-Security-Policy") == "" {
				t.Fatalf("missing security headers: %v", header)
			}
			if test.method == http.MethodHead && response.Body.Len() != 0 {
				t.Fatalf("HEAD wrote a response body: %q", response.Body)
			}
			if strings.Contains(response.Body.String(), "private-panic") || strings.Contains(output.String(), "private-") {
				t.Fatal("request data or panic value leaked")
			}
			records := readHTTPLog(t, &output)
			if len(records) != 1 {
				t.Fatalf("access log count=%d", len(records))
			}
			record := records[0]
			if record.Message != "http request completed" || record.Method != test.method || record.Status != test.status || record.Route != test.route || record.Level != test.level || record.RequestID == "" || record.RequestID != header.Get(echo.HeaderXRequestID) {
				t.Fatalf("access log=%+v", record)
			}
			if test.target == "/panic" && record.Stack == "" {
				t.Fatal("missing panic stack")
			}
		})
	}
}

func TestEchoAbortsResponseWhenCommittedHandlerPanics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var output bytes.Buffer
	app := &Server{Log: slog.New(slog.NewJSONHandler(&output, nil))}
	handler := app.Handler(config.Env{}).(*echo.Echo)
	handler.GET("/partial", func(c *echo.Context) error {
		_, _ = c.Response().Write([]byte("prefix"))
		c.Response().(http.Flusher).Flush()
		panic("private-stream-panic")
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/partial", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || string(body) != "prefix" || err != io.ErrUnexpectedEOF {
		t.Fatalf("response=%d %q, err=%v", response.StatusCode, body, err)
	}
	server.Close()
	if strings.Contains(output.String(), "private-stream-panic") {
		t.Fatal("panic value leaked")
	}
	records := readHTTPLog(t, &output)
	if len(records) != 1 || records[0].Status != http.StatusOK || records[0].Level != "ERROR" || records[0].Stack == "" {
		t.Fatalf("panic logs=%+v", records)
	}
}

func TestEchoLogsConnectStreamFailureWithHTTPStatusOK(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var output bytes.Buffer
	app := &Server{Log: slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	server := httptest.NewServer(app.Handler(config.Env{}))
	defer server.Close()
	client := clarav1connect.NewCloudServiceClient(server.Client(), server.URL+"/rpc")
	request := connect.NewRequest(&v1.WatchConversationRequest{Id: "private-conversation"})
	stream, err := client.WatchConversation(ctx, request)
	if err == nil {
		if stream.Receive() {
			t.Fatal("unauthorized client received a stream event")
		}
		err = stream.Err()
		_ = stream.Close()
	}
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("connect error=%v", err)
	}
	server.Close()
	if strings.Contains(output.String(), "private-conversation") {
		t.Fatal("request payload leaked")
	}
	records := readHTTPLog(t, &output)
	if len(records) != 3 {
		t.Fatalf("stream logs=%+v", records)
	}
	opened, completed, access := records[0], records[1], records[2]
	if opened.Message != "connect stream started" || completed.Message != "connect request completed" || completed.Procedure != clarav1connect.CloudServiceWatchConversationProcedure || completed.Code != "unauthenticated" || access.Status != http.StatusOK || access.Route != "/rpc"+completed.Procedure || opened.RequestID == "" || opened.RequestID != completed.RequestID || opened.RequestID != access.RequestID {
		t.Fatalf("stream logs=%+v", records)
	}
}

func TestEchoRelayWebSocketUpgrade(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	database, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := testutil.Account(ctx, database, "relay", "relay@example.test"); err != nil {
		t.Fatal(err)
	}
	accounts := auth.Service{DB: database}
	token, _, err := accounts.RotateKey(ctx, audit.Actor{Identity: "relay"})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	relays, err := relay.New(database, accounts, config.Env{}, logger)
	if err != nil {
		t.Fatal(err)
	}
	app := &Server{Relay: relays, Log: logger}
	handler := app.Handler(config.Env{})
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	socket, handshake, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	if err := socket.Write(ctx, websocket.MessageText, []byte(`{"type":"private-frame"}`)); err != nil {
		t.Fatal(err)
	}
	_, message, err := socket.Read(ctx)
	if err != nil || !bytes.Contains(message, []byte("invalid_request")) {
		t.Fatalf("socket message=%s, err=%v", message, err)
	}
	if err := socket.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if strings.Contains(output.String(), "private-frame") || strings.Contains(output.String(), token) {
		t.Fatal("socket payload or token leaked")
	}
	records := readHTTPLog(t, &output)
	if len(records) != 2 || records[0].Message != "websocket request started" || records[1].Status != http.StatusSwitchingProtocols || records[0].RequestID == "" || records[0].RequestID != records[1].RequestID || handshake.Header.Get(echo.HeaderXRequestID) != records[0].RequestID {
		t.Fatalf("socket logs=%+v", records)
	}
}
