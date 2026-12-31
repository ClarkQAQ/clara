package server

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"connectrpc.com/connect"
)

func TestSignedDownloadRangeAndChangedContents(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, WebSessionKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	if err := testutil.Account(ctx, database, "test", "file@test.local"); err != nil {
		t.Fatal(err)
	}
	objects, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	authentication := auth.Service{DB: database, Config: cfg}
	token, err := authentication.Issue(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	app := &Server{Context: Context{Auth: authentication, Blobs: objects, Log: slog.Default()}}
	if err := objects.Write(ctx, "test", "/report.txt", []byte("0123456789"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	request := connect.NewRequest(&v1.CreateDownloadRequest{Path: "/report.txt"})
	request.Header().Set("Authorization", "Bearer "+token)
	result, err := app.endpoints().CreateDownload(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	handler := app.Handler(cfg)
	recorder := httptest.NewRecorder()
	read := httptest.NewRequestWithContext(t.Context(), http.MethodGet, result.Msg.Url, nil)
	read.Header.Set("Range", "bytes=2-4")
	handler.ServeHTTP(recorder, read)
	if recorder.Code != http.StatusPartialContent || recorder.Body.String() != "234" {
		t.Fatalf("range %d %q", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodHead, result.Msg.Url, nil))
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Length") != "10" || recorder.Body.Len() != 0 {
		t.Fatalf("HEAD %d %q %q", recorder.Code, recorder.Header().Get("Content-Length"), recorder.Body.String())
	}
	if err := objects.Write(ctx, "test", "/report.txt", []byte("new content"), 0600, false, true); err != nil {
		t.Fatal(err)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, result.Msg.Url, nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatal("old ticket exposed changed contents")
	}
}
