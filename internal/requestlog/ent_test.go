package requestlog

import (
	"testing"
	"time"

	"clara-cloud/ent"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil/postgresfixture"
)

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
	id, enabled, err := service.StartObserved(ctx, Entry{Account: "account", Alias: "model", Protocol: "responses"},
		Body{State: "saved", Format: "json", Data: []byte("input")}, 32)
	if err != nil || !enabled {
		t.Fatalf("start observed: %d %t %v", id, enabled, err)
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
		Body{State: "saved"}, 32)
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
}
