package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	auth "clara/internal/selected/account/cloud"
	audit "clara/internal/selected/audit/cloud"
	requestlog "clara/internal/selected/observability/cloud"
	"clara/internal/selected/observability/cloud/api"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestDiagnosticsCountsBlobBytes(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		admin := seedServerAccount(t, ctx, db, "admin@diagnostics.test", true)
		app := &Server{Context: Context{Auth: auth.Service{DB: db}, Log: slog.Default()}}
		token, err := app.Auth.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		req := preferenceRequest(&v1.GetDiagnosticsRequest{}, token)
		if result, err := app.endpoints().GetDiagnostics(ctx, req); err != nil || result.Msg.Accounts != 1 || result.Msg.Blobs != 0 || result.Msg.BlobBytes != 0 {
			t.Fatalf("diagnostics for empty blob storage: %v %v", result, err)
		}
		if err := db.Blob.CreateBulk(
			db.Blob.Create().SetID("first").SetChecksum(1).SetSize(7).SetTouchedAt(0),
			db.Blob.Create().SetID("second").SetChecksum(2).SetSize(12).SetTouchedAt(0),
		).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if result, err := app.endpoints().GetDiagnostics(ctx, req); err != nil || result.Msg.Blobs != 2 || result.Msg.BlobBytes != 19 {
			t.Fatalf("diagnostics for stored blobs: %v %v", result, err)
		}
	})
}

func TestLogRetentionPrunesAndAudits(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		admin := seedServerAccount(t, ctx, db, "admin@retention.test", true)
		app := &Server{Context: Context{Auth: auth.Service{DB: db}, Log: slog.Default()}}
		token, err := app.Auth.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		logs := requestlog.New(db)
		aged, err := logs.Start(ctx, admin.ID, "model", "responses", 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := logs.Finish(ctx, aged, "succeeded", 200, nil, nil); err != nil {
			t.Fatal(err)
		}
		created := time.Now()
		cutoff := created.Add(-48 * 24 * time.Hour).UnixMilli()
		if err := db.RequestLog.UpdateOneID(aged).SetCreatedAt(cutoff).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *ent.Tx) error {
			return audit.Record(ctx, tx, audit.Actor{Identity: admin.ID}, "test.old", "test", nil, nil, nil)
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.AuditEntry.Update().SetCreatedAt(cutoff).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().SetLogRetention(ctx, preferenceRequest(&v1.SetLogRetentionRequest{
			BodyLimitBytes: proto.Int64(4),
		}, token)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.RequestLog.Get(ctx, aged); err != nil {
			t.Fatalf("body-only adjustment pruned an existing request: %v", err)
		}
		_, captureLimit, err := logs.StartObserved(ctx, requestlog.Entry{}, requestlog.Body{State: "saved"}, true)
		if err != nil || captureLimit != 4 {
			t.Fatalf("capture limit after adjustment = %d, error = %v", captureLimit, err)
		}
		request := &v1.SetLogRetentionRequest{
			RequestDays: proto.Int32(1), RequestCount: proto.Int32(7), AuditDays: proto.Int32(1), RecordBodies: proto.Bool(true),
		}
		if _, err := app.endpoints().SetLogRetention(ctx, preferenceRequest(request, token)); err != nil {
			t.Fatal(err)
		}
		settings, err := app.endpoints().GetLogRetention(ctx, preferenceRequest(&v1.GetLogRetentionRequest{}, token))
		if err != nil || settings.Msg.RequestDays != 1 || settings.Msg.RequestCount != 7 ||
			settings.Msg.AuditDays != 1 || !settings.Msg.RecordBodies || settings.Msg.BodyLimitBytes != 4 {
			t.Fatalf("retention settings: %v %v", settings, err)
		}
		if _, err := db.RequestLog.Get(ctx, aged); !ent.IsNotFound(err) {
			t.Fatalf("aged request was not pruned: %v", err)
		}
		if _, err := app.endpoints().ClearRequestLogs(ctx, preferenceRequest(&v1.ClearRequestLogsRequest{
			From: created.Add(-time.Hour).UnixMilli(), Until: created.Add(time.Hour).UnixMilli(),
		}, token)); err != nil {
			t.Fatal(err)
		}
		recorded, err := app.endpoints().ListAudit(ctx, preferenceRequest(&v1.ListAuditRequest{}, token))
		if err != nil || len(recorded.Msg.Entries) != 3 ||
			recorded.Msg.Entries[0].Action != "requests.clear" || recorded.Msg.Entries[1].Action != "logs.retention.update" {
			t.Fatalf("retention audit: %v %v", recorded, err)
		}
	})
}

func TestRequestStreamReplaysAcrossConnections(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := config.Env{Registration: true}
	var pollLogged, writeLogged atomic.Bool
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.MessageKey {
				message := attr.Value.String()
				if strings.Contains(message, "FROM `request_changes` WHERE") && strings.Contains(message, " > ?") {
					pollLogged.Store(true)
				}
				if strings.Contains(message, "INSERT INTO `request_changes`") {
					writeLogged.Store(true)
				}
			}
			return attr
		},
	}))
	dir := t.TempDir()
	previousLogger, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(logger)
	root, err := testutil.Open(ctx, dir)
	slog.SetDefault(previousLogger)
	log.SetOutput(writer)
	log.SetFlags(flags)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	authenticator := auth.Service{DB: root, Config: cfg}
	admin := seedServerAccount(t, ctx, root, "admin@example.test", true)
	member := seedServerAccount(t, ctx, root, "member@example.test", false)
	app := &Server{Context: Context{Auth: authenticator, Log: slog.Default()}}
	server := httptest.NewServer(app.Handler(cfg))
	defer server.Close()
	client := cloudv1connect.NewCloudServiceClient(http.DefaultClient, server.URL+"/api/rpc")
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
	start := time.Now().Add(-10 * time.Second).UnixMilli()
	seq, _, err := logs.StartObserved(ctx, requestlog.Entry{
		Account: admin.ID, Alias: "model", Protocol: "agent",
		Started: start + 3000, RetryStartedAt: start, PriorFailedMs: 2000,
	}, requestlog.Body{}, false)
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
	if entry := first.Msg().Entry; entry.RetryStartedAt != start || entry.PriorFailedMs != 2000 || entry.StartedAt != start+3000 {
		t.Fatalf("running retry timing: %v", entry)
	}
	cursor := first.Msg().Cursor
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	attempts := []requestlog.Attempt{{
		Channel: "target", Result: "succeeded", DurationMs: 3000, FirstOutputAt: new(start + 4000), OutputMs: new(int64(2000)),
	}}
	if err := logs.FinishPriced(ctx, seq, start+6000, "succeeded", 200, attempts, nil, nil, new(5.0), nil, "model", nil, nil); err != nil {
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
	replayed := reconnected.Msg().Entry
	if replayed.RetryStartedAt != start || replayed.PriorFailedMs != 2000 || replayed.FinishedAt != start+6000 || replayed.GetTps() != 5 {
		t.Fatalf("replayed timing: %v", replayed)
	}
	var recorded []requestlog.Attempt
	if err := json.Unmarshal([]byte(replayed.AttemptsJson), &recorded); err != nil || len(recorded) != 1 ||
		recorded[0].FirstOutputAt == nil || *recorded[0].FirstOutputAt != start+4000 || recorded[0].OutputMs == nil || *recorded[0].OutputMs != 2000 {
		t.Fatalf("replayed attempt: %s %v", replayed.AttemptsJson, err)
	}
	if pollLogged.Load() {
		t.Error("request change polling SQL was logged")
	}
	if !writeLogged.Load() {
		t.Error("request change writes were not logged")
	}
}

func TestLogBodyAuthorizationAndAccountSnapshots(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{Registration: true}
	root, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	authn := auth.Service{DB: root, Config: cfg}
	admin := seedServerAccount(t, ctx, root, "admin@example.test", true)
	member := seedServerAccount(t, ctx, root, "member@example.test", false)
	grant := func(id string) string {
		t.Helper()
		token, err := authn.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
	adminAuth, memberAuth := grant(admin.ID), grant(member.ID)
	app := &Server{Context: Context{Auth: authn, Log: slog.Default()}}
	srv := httptest.NewServer(app.Handler(cfg))
	defer srv.Close()
	client := cloudv1connect.NewCloudServiceClient(srv.Client(), srv.URL+"/api/rpc")
	name := "First display name"
	rename := func() {
		t.Helper()
		if _, err := authn.Edit(ctx, audit.Actor{Identity: admin.ID}, auth.Edit{ID: member.ID, Email: member.Email, DisplayName: &name, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	rename()
	logs := requestlog.New(root)
	start := time.Now().Add(-10 * time.Second).UnixMilli()
	seq, _, err := logs.StartObserved(ctx, requestlog.Entry{
		Account: member.ID, AccountName: name, Alias: "model", Protocol: "agent",
		Started: start + 3000, RetryStartedAt: start, PriorFailedMs: 2000,
	}, requestlog.Body{State: "saved", Format: "application/json", Data: []byte("client body")}, true)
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
	if len(entries) != 2 || entries[1].RetryStartedAt != start || entries[1].PriorFailedMs != 2000 ||
		entries[0].RetryStartedAt != 0 || entries[0].PriorFailedMs != 0 {
		t.Fatalf("request timing: %v", entries)
	}
	if entries[1].AccountReference.Label != name || entries[1].CacheHitRate == nil || *entries[1].CacheHitRate != 0.25 ||
		entries[1].OutputTokens == nil || *entries[1].OutputTokens != 0 || entries[0].CacheHitRate != nil || entries[0].OutputTokens != nil {
		t.Fatalf("summaries: %v", entries)
	}
	historyReq := connect.NewRequest(&v1.ListRequestLogsRequest{HistoryOnly: true, Before: legacy})
	historyReq.Header().Set("Authorization", adminAuth)
	history, err := client.ListRequestLogs(ctx, historyReq)
	if err != nil || len(history.Msg.Entries) != 1 || history.Msg.Entries[0].Sequence != entries[1].Sequence ||
		history.Msg.Stats != nil || history.Msg.Cursor != 0 || len(history.Msg.Running) != 0 {
		t.Fatalf("history only: %v %v", history, err)
	}
	if err := authn.Delete(ctx, audit.Actor{Identity: admin.ID}, member.ID); err != nil {
		t.Fatal(err)
	}
	entries = list()
	if !entries[1].AccountReference.Deleted || entries[1].AccountReference.Label != "First display name" || entries[0].AccountReference.Label != "Deleted account" ||
		!entries[0].AccountReference.LabelIsPlaceholder || entries[1].AccountReference.LabelIsPlaceholder {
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
		download, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+ticket.Msg.Url, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := srv.Client().Do(download)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != 200 || !strings.Contains(response.Header.Get("Content-Disposition"), "attachment") {
			t.Fatalf("export: %d %v", response.StatusCode, err)
		}
		var exported struct {
			requestlog.Entry
			Input  *observabilityapi.ExportedBody `json:"input_body"`
			Output *observabilityapi.ExportedBody `json:"output_body"`
		}
		if err := json.Unmarshal(raw, &exported); err != nil {
			t.Fatal(err)
		}
		if exported.RetryStartedAt != start || exported.PriorFailedMs != 2000 || exported.Started != start+3000 {
			t.Fatalf("exported timing: %s", raw)
		}
		if include {
			if exported.Input == nil || exported.Output == nil || *exported.Input.Content != "client body" || *exported.Output.Content != "server body" {
				t.Fatalf("exported bodies: %s", raw)
			}
		} else if exported.Input != nil || exported.Output != nil || strings.Contains(string(raw), "client body") {
			t.Fatalf("metadata export contained body: %s", raw)
		}
		response, err = srv.Client().Do(download)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 404 {
			t.Fatal("export ticket was reusable")
		}
	}
}
