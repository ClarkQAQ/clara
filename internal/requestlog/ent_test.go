package requestlog

import (
	"encoding/json"
	"testing"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/entstore"
	"clara/internal/testutil/postgresfixture"
)

func TestAccountSnapshotScopesRunningAndHistory(t *testing.T) {
	ctx := t.Context()
	database, err := entstore.Initialize(ctx, entstore.Config{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	service := New(database)
	start := func(account, protocol string) int64 {
		t.Helper()
		id, err := service.Start(ctx, account, "requested-model", protocol, 1, json.RawMessage(`{"input":"2","output":"1"}`))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	finish := func(id int64) {
		t.Helper()
		amount := "0.01"
		total := int64(6)
		if err := service.FinishPriced(ctx, id, 0, "succeeded", 200, []Attempt{{Channel: "private"}},
			&Usage{Total: &total}, &Upstream{Channel: "private"}, nil, nil, "requested-model", &amount, nil); err != nil {
			t.Fatal(err)
		}
	}
	finish(start("alice", "responses"))
	finish(start("alice", "agent"))
	finish(start("bob", "completions"))
	ownRunning := start("alice", "responses.websocket")
	start("alice", "agent")
	start("bob", "responses.websocket")
	result, err := service.SnapshotAccount(ctx, "alice", Filter{Account: "bob", Source: "api"}, 0)
	if err != nil || result.Count != 1 || result.Tokens != 6 || len(result.Entries) != 1 || len(result.Running) != 1 || result.Running[0].Sequence != ownRunning {
		t.Fatalf("own API requests: %+v %v", result, err)
	}
	entry := result.Entries[0]
	if entry.Account != "alice" || entry.Upstream != nil || entry.Amount != nil || len(entry.Price) != 0 || len(entry.Attempts) != 0 {
		t.Fatalf("unexpected account log fields: %+v", entry)
	}
}

func TestEntRequestLog(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		exerciseEntRequestLog(t, entstore.Config{DataRoot: t.TempDir()})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		exerciseEntRequestLog(t, entstore.Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
	})
}

func exerciseEntRequestLog(t *testing.T, config entstore.Config) {
	t.Helper()
	ctx := t.Context()
	database, err := entstore.Initialize(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	service := New(database)
	id, limit, err := service.StartObserved(ctx, Entry{Account: "account", Alias: "model", Protocol: "responses"},
		Body{State: "saved", Format: "json", Data: []byte("input")}, true)
	if err != nil || limit != DefaultBodyLimit {
		t.Fatalf("start observed: %d %d %v", id, limit, err)
	}
	first, err := service.Snapshot(ctx, Filter{}, 0)
	if err != nil || len(first.Running) != 1 || first.Running[0].Sequence != id || first.Cursor == 0 {
		t.Fatalf("running snapshot: %+v %v", first, err)
	}
	total := int64(17)
	output := Body{State: "saved", Format: "sse", Data: []byte("output")}
	if err := service.FinishObserved(ctx, id, "succeeded", 200, []Attempt{{Channel: "test", Result: "succeeded"}},
		&Usage{Total: &total}, nil, nil, &output); err != nil {
		t.Fatal(err)
	}
	updates, err := service.Updates(ctx, first.Cursor)
	if err != nil || len(updates) != 1 || updates[0].Entry == nil || updates[0].Entry.State != "succeeded" || updates[0].Cursor <= first.Cursor {
		t.Fatalf("finish updates: %+v %v", updates, err)
	}
	body, err := service.Body(ctx, id, "output")
	if err != nil || body.State != "saved" || string(body.Data) != "output" {
		t.Fatalf("saved output: %+v %v", body, err)
	}
	var downloaded int
	err = service.Download(ctx, Filter{Account: "account"}, true, func(entry Entry, input, output Body) error {
		downloaded++
		if entry.Upstream == nil || entry.Upstream.Channel != "test" || string(input.Data) != "input" || string(output.Data) != "output" {
			t.Fatalf("download: %+v %+v %+v", entry, input, output)
		}
		return nil
	})
	if err != nil || downloaded != 1 {
		t.Fatalf("downloaded %d log entries: %v", downloaded, err)
	}
	location := time.FixedZone("test", 9*60*60)
	now := time.Now().In(location)
	year, month, day := now.Date()
	calendar := time.Date(year, month, day, 0, 0, 0, 0, location)
	finished, err := service.Snapshot(ctx, Filter{Account: "account", CalendarFrom: calendar, CalendarUntil: calendar.AddDate(0, 0, 1)}, 0)
	if err != nil || len(finished.Running) != 0 || finished.Count != 1 || finished.Succeeded != 1 ||
		finished.Tokens != 17 || len(finished.Days) != 1 || finished.Days[0].Count != 1 || len(finished.Hours) != 0 {
		t.Fatalf("calendar snapshot: %+v %v", finished, err)
	}

	pending, _, err := service.StartObserved(ctx, Entry{Account: "account", Alias: "model", Protocol: "responses"},
		Body{State: "saved"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	body, err = service.Body(ctx, pending, "output")
	if err != nil || body.State != "interrupted" {
		t.Fatalf("recovered output: %+v %v", body, err)
	}
	err = database.Write(ctx, func(tx *ent.Tx) error {
		count, err := service.Clear(ctx, tx, 0, time.Now().Add(time.Minute).UnixMilli())
		if err == nil && count != 2 {
			t.Fatalf("cleared %d completed requests", count)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings, err := database.RequestSetting.Get(ctx, 1); err != nil || settings.CompletedCount != 0 {
		t.Fatalf("completed request counter: %+v %v", settings, err)
	}
	if _, err := service.Body(ctx, pending, "output"); !ent.IsNotFound(err) {
		t.Fatalf("cleared log body still accessible: %v", err)
	}

	t.Run("RetryTiming", func(t *testing.T) {
		testRetryTiming(t, service)
	})
}

func testRetryTiming(t *testing.T, service Store) {
	ctx := t.Context()
	start := time.Now().Add(-10 * time.Second).UnixMilli()
	entry := Entry{
		Account: "account", Alias: "model", Protocol: "agent",
		Started: start + 3000, RetryStartedAt: start, PriorFailedMs: 2000,
	}
	id, _, err := service.StartObserved(ctx, entry, Body{}, false)
	if err != nil {
		t.Fatal(err)
	}
	running, err := service.Snapshot(ctx, Filter{}, 0)
	if err != nil || len(running.Running) != 1 || running.Running[0].RetryStartedAt != start || running.Running[0].PriorFailedMs != 2000 {
		t.Fatalf("running retry: %+v %v", running, err)
	}
	finished := start + 6000
	attempts := []Attempt{
		{Channel: "unavailable", Result: "unavailable"},
		{Channel: "active", Result: "succeeded", DurationMs: 3000, FirstOutputAt: &finished, OutputMs: new(int64)},
	}
	if err := service.FinishPriced(ctx, id, finished, "succeeded", 200, attempts, nil, nil, nil, nil, "model", nil, nil); err != nil {
		t.Fatal(err)
	}
	filter := Filter{From: entry.Started}
	snapshot, err := service.Snapshot(ctx, filter, 0)
	if err != nil || len(snapshot.Entries) != 1 || snapshot.P95 != 3000 {
		t.Fatalf("request timing: %+v %v", snapshot, err)
	}
	row := snapshot.Entries[0]
	if row.Started != entry.Started || row.Finished != finished || row.RetryStartedAt != start || row.PriorFailedMs != 2000 {
		t.Fatalf("retry timing: %+v", row)
	}
	var recorded []struct {
		DurationMs    *int64 `json:"duration_ms"`
		FirstOutputAt *int64 `json:"first_output_at"`
		OutputMs      *int64 `json:"output_ms"`
	}
	if err := json.Unmarshal(row.Attempts, &recorded); err != nil || len(recorded) != 2 ||
		recorded[0].DurationMs == nil || *recorded[0].DurationMs != 0 || recorded[0].FirstOutputAt != nil || recorded[0].OutputMs != nil ||
		recorded[1].FirstOutputAt == nil || *recorded[1].FirstOutputAt != finished || recorded[1].OutputMs == nil || *recorded[1].OutputMs != 0 {
		t.Fatalf("attempt timing: %s %v", row.Attempts, err)
	}
	account, err := service.SnapshotAccount(ctx, entry.Account, filter, 0)
	if err != nil || len(account.Entries) != 1 || account.P95 != 3000 || account.Entries[0].RetryStartedAt != 0 || account.Entries[0].PriorFailedMs != 0 {
		t.Fatalf("account log timing: %+v %v", account, err)
	}
}
