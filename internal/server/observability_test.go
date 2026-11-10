package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/requestlog"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
)

func TestRequestStreamReplaysAcrossConnections(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := config.Env{Registration: true, SessionTTL: time.Hour}
	root, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	authenticator := auth.Service{DB: root, Config: cfg}
	admin, err := authenticator.Register(ctx, "admin@example.test", "admin-password")
	if err != nil {
		t.Fatal(err)
	}
	member, err := authenticator.Register(ctx, "member@example.test", "member-password")
	if err != nil {
		t.Fatal(err)
	}
	app := &Server{Auth: authenticator, Log: slog.Default()}
	server := httptest.NewServer(app.Handler(cfg))
	defer server.Close()
	client := clarav1connect.NewCloudServiceClient(http.DefaultClient, server.URL+"/rpc")
	watch := func(ctx context.Context, account string, cursor int64) (*connect.ServerStreamForClient[v1.WatchRequestLogsResponse], error) {
		token, err := authenticator.Issue(ctx, account)
		if err != nil {
			return nil, err
		}
		req := connect.NewRequest(&v1.WatchRequestLogsRequest{After: cursor})
		req.Header().Set("Authorization", "Bearer "+token)
		return client.WatchRequestLogs(ctx, req)
	}
	denied, err := watch(ctx, member.ID, 0)
	if err == nil {
		if denied.Receive() {
			t.Fatal("normal account got log events")
		}
		err = denied.Err()
		_ = denied.Close()
	}
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("watch permission: %v", err)
	}
	logs := requestlog.New(root)
	seq, err := logs.Start(ctx, admin.ID, "model", "responses", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch(ctx, admin.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if !first.Receive() {
		t.Fatal(first.Err())
	}
	if !first.Receive() || first.Msg().GetEntry().GetState() != "running" {
		t.Fatalf("running event: %v", first.Err())
	}
	cursor := first.Msg().Cursor
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := logs.Finish(ctx, seq, "succeeded", 200, nil, nil); err != nil {
		t.Fatal(err)
	}
	reconnected, err := watch(ctx, admin.ID, cursor)
	if err != nil {
		t.Fatal(err)
	}
	defer reconnected.Close()
	if !reconnected.Receive() {
		t.Fatal(reconnected.Err())
	}
	if !reconnected.Receive() || reconnected.Msg().Cursor <= cursor || reconnected.Msg().GetEntry().GetState() != "succeeded" {
		t.Fatalf("replayed event: %v", reconnected.Err())
	}
}

func TestLogBodyAuthorizationAndAccountSnapshots(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{Registration: true, SessionTTL: time.Hour}
	root, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	authn := auth.Service{DB: root, Config: cfg}
	admin, err := authn.Register(ctx, "admin@example.test", "admin-password")
	if err != nil {
		t.Fatal(err)
	}
	member, err := authn.Register(ctx, "member@example.test", "member-password")
	if err != nil {
		t.Fatal(err)
	}
	grant := func(id string) string {
		t.Helper()
		token, err := authn.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
	adminAuth, memberAuth := grant(admin.ID), grant(member.ID)
	app := &Server{Auth: authn, Log: slog.Default()}
	srv := httptest.NewServer(app.Handler(cfg))
	defer srv.Close()
	client := clarav1connect.NewCloudServiceClient(srv.Client(), srv.URL+"/rpc")
	name := "First display name"
	rename := func() {
		t.Helper()
		if _, err := authn.Edit(ctx, audit.Actor{Identity: admin.ID}, auth.Edit{ID: member.ID, Email: member.Email, DisplayName: &name, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	rename()
	logs := requestlog.New(root)
	seq, _, err := logs.StartObserved(ctx, requestlog.Entry{Account: member.ID, AccountName: name, Alias: "model"}, requestlog.Body{State: "saved", Format: "application/json", Data: []byte("client body")}, 256)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := logs.Start(ctx, member.ID, "legacy", "responses", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	input, output, cached := int64(8), int64(0), int64(2)
	if err := logs.FinishObserved(ctx, seq, "succeeded", 200, nil, &requestlog.Usage{Input: &input, Output: &output, Cached: &cached}, nil, nil,
		&requestlog.Body{State: "saved", Format: "application/json", Data: []byte("server body")}); err != nil {
		t.Fatal(err)
	}
	if err := logs.Finish(ctx, legacy, "succeeded", 200, nil, &requestlog.Usage{Input: &input}); err != nil {
		t.Fatal(err)
	}
	read := func(authorization string, sequence int64) (*connect.Response[v1.GetRequestLogBodyResponse], error) {
		req := connect.NewRequest(&v1.GetRequestLogBodyRequest{Sequence: sequence, Direction: "input"})
		req.Header().Set("Authorization", authorization)
		return client.GetRequestLogBody(ctx, req)
	}
	if _, err := read(memberAuth, seq); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("body permission: %v", err)
	}
	if result, err := read(adminAuth, seq); err != nil || result.Msg.State != "saved" || string(result.Msg.Body) != "client body" {
		t.Fatalf("body: %v %v", result, err)
	}
	if result, err := read(adminAuth, legacy); err != nil || result.Msg.State != "unavailable" {
		t.Fatalf("legacy body: %v %v", result, err)
	}
	list := func() []*v1.RequestLog {
		t.Helper()
		req := connect.NewRequest(&v1.ListRequestLogsRequest{})
		req.Header().Set("Authorization", adminAuth)
		result, err := client.ListRequestLogs(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return result.Msg.Entries
	}
	name = "Renamed display"
	rename()
	entries := list()
	if entries[1].AccountReference.Label != name || entries[1].CacheHitRate == nil || *entries[1].CacheHitRate != 0.25 ||
		entries[1].OutputTokens == nil || *entries[1].OutputTokens != 0 || entries[0].CacheHitRate != nil || entries[0].OutputTokens != nil {
		t.Fatalf("summaries: %v", entries)
	}
	if err := authn.Delete(ctx, audit.Actor{Identity: admin.ID}, member.ID); err != nil {
		t.Fatal(err)
	}
	entries = list()
	if !entries[1].AccountReference.Deleted || entries[1].AccountReference.Label != "First display name" || entries[0].AccountReference.Label != "已删除账号" {
		t.Fatalf("deleted references: %v", entries)
	}
	auditReq := connect.NewRequest(&v1.ListAuditRequest{})
	auditReq.Header().Set("Authorization", adminAuth)
	audits, err := client.ListAudit(ctx, auditReq)
	if err != nil || audits.Msg.Entries[0].TargetAccount.Label != name || !audits.Msg.Entries[0].TargetAccount.Deleted {
		t.Fatalf("audit target: %v %v", audits, err)
	}
	for _, include := range []bool{false, true} {
		req := connect.NewRequest(&v1.CreateRequestLogExportRequest{
			Filter: &v1.LogFilter{Model: "model", Until: time.Now().Add(time.Minute).UnixMilli()}, IncludeBodies: include,
		})
		req.Header().Set("Authorization", adminAuth)
		ticket, err := client.CreateRequestLogExport(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		url := srv.URL + ticket.Msg.Url
		response, err := srv.Client().Get(url)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != 200 || !strings.Contains(response.Header.Get("Content-Disposition"), "attachment") {
			t.Fatalf("export: %d %v", response.StatusCode, err)
		}
		var exported struct {
			Input  *exportedBody `json:"input_body"`
			Output *exportedBody `json:"output_body"`
		}
		if err := json.Unmarshal(raw, &exported); err != nil {
			t.Fatal(err)
		}
		if include {
			if exported.Input == nil || exported.Output == nil || *exported.Input.Content != "client body" || *exported.Output.Content != "server body" {
				t.Fatalf("exported bodies: %s", raw)
			}
		} else if exported.Input != nil || exported.Output != nil || strings.Contains(string(raw), "client body") {
			t.Fatalf("metadata export contained body: %s", raw)
		}
		response, err = srv.Client().Get(url)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 404 {
			t.Fatal("export ticket was reusable")
		}
	}
}
