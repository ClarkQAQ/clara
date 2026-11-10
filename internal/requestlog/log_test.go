package requestlog

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"clara-cloud/internal/db"
)

func TestSnapshotReplayRetentionAndRecovery(t *testing.T) {
	ctx := context.Background()
	root, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	logs := New(root)
	start := func(alias string) int64 {
		t.Helper()
		id, err := logs.Start(ctx, "account", alias, "responses", 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	finish := func(id int64) {
		t.Helper()
		tokens := int64(4)
		if err := logs.Finish(ctx, id, "succeeded", 200, nil, &Usage{Total: &tokens}); err != nil {
			t.Fatal(err)
		}
	}
	running := start("running")
	before, err := logs.Snapshot(ctx, Filter{}, 0)
	if err != nil || len(before.Running) != 1 || before.Cursor == 0 {
		t.Fatalf("initial snapshot %+v %v", before, err)
	}
	a := start("first")
	finish(a)
	b := start("second")
	finish(b)
	changes, err := logs.Updates(ctx, before.Cursor)
	if err != nil || len(changes) != 4 || changes[3].Entry.Sequence != b {
		t.Fatalf("replay %+v %v", changes, err)
	}
	if _, err := logs.DB.ExecContext(ctx, "UPDATE request_settings SET max_entries=1"); err != nil {
		t.Fatal(err)
	}
	c := start("new")
	finish(c)
	snapshot, err := logs.Snapshot(ctx, Filter{}, 0)
	if err != nil || snapshot.Count != 1 || snapshot.Tokens != 4 || len(snapshot.Hours) != 1 || len(snapshot.Running) != 1 || snapshot.Entries[0].Sequence != c {
		t.Fatalf("retained snapshot %+v %v", snapshot, err)
	}
	if _, err := logs.DB.ExecContext(ctx, "UPDATE request_settings SET cursor_floor=?", before.Cursor+1); err != nil {
		t.Fatal(err)
	}
	changes, err = logs.Updates(ctx, before.Cursor)
	if err != nil || len(changes) != 1 || !changes[0].Reset {
		t.Fatalf("expired cursor %+v %v", changes, err)
	}
	created := snapshot.Entries[0].Started
	for _, filter := range []Filter{{Until: created}, {From: created + 1}} {
		result, err := logs.Snapshot(ctx, filter, 0)
		if err != nil || result.Count != 0 || len(result.Entries) != 0 || len(result.Running) != 1 {
			t.Fatalf("time boundary %+v %v", result, err)
		}
	}
	var exported []Entry
	if err := logs.Export(ctx, Filter{From: created, Until: created + 1}, func(e Entry) error { exported = append(exported, e); return nil }); err != nil || len(exported) != 1 {
		t.Fatalf("export %+v %v", exported, err)
	}
	err = logs.DB.Transaction(ctx, func(tx *sql.Tx) error {
		count, err := Clear(ctx, tx, created, created+1)
		if count != 1 {
			t.Errorf("cleared %d records", count)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := logs.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := logs.Snapshot(ctx, Filter{Until: time.Now().Add(time.Second).UnixMilli()}, 0)
	if err != nil || len(result.Running) != 0 || len(result.Entries) != 1 || result.Entries[0].State != "interrupted" || result.Entries[0].Sequence != running {
		t.Fatalf("recovery %+v %v", result, err)
	}
}

func TestDailyUsageHonorsLocalMidnightAndDST(t *testing.T) {
	ctx := context.Background()
	root, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	stamp := func(value string) int64 {
		t.Helper()
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
		return at.UnixMilli()
	}
	logs := New(root)
	if _, err := logs.DB.ExecContext(ctx, "UPDATE request_settings SET days=3650"); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		"2026-03-08T04:59:59Z",
		"2026-03-08T05:00:00Z",
		"2026-03-09T03:59:59Z",
		"2026-03-09T04:00:00Z",
	} {
		id, err := logs.Start(ctx, "account", "model", "responses", 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		total := int64(10)
		if err := logs.Finish(ctx, id, "succeeded", 200, nil, &Usage{Total: &total}); err != nil {
			t.Fatal(err)
		}
		if _, err := logs.DB.ExecContext(ctx, "UPDATE request_logs SET created_at=? WHERE sequence=?", stamp(value), id); err != nil {
			t.Fatal(err)
		}
	}
	filter := Filter{From: stamp("2026-03-08T04:00:00Z"), Until: stamp("2026-03-09T04:00:00Z")}
	filter.CalendarFrom, filter.CalendarUntil, err = CalendarBounds(location, "", filter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := logs.Snapshot(ctx, filter, 0)
	if err != nil || len(snapshot.Days) != 2 {
		t.Fatalf("calendar: %+v %v", snapshot.Days, err)
	}
	want := []Day{{Date: "2026-03-07", Count: 1, Tokens: 10}, {Date: "2026-03-08", Count: 2, Tokens: 20}}
	for i, day := range snapshot.Days {
		if day != want[i] {
			t.Errorf("day %d: %+v, want %+v", i, day, want[i])
		}
	}
}

func TestBodyRetentionLimitAndClear(t *testing.T) {
	ctx := context.Background()
	root, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	logs := New(root)
	finish := func(id int64, output *Body) {
		t.Helper()
		if err := logs.FinishObserved(ctx, id, "succeeded", 200, nil, nil, nil, nil, output); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(id int64, direction, state, data string) {
		t.Helper()
		body, err := logs.Body(ctx, id, direction)
		if err != nil || body.State != state || string(body.Data) != data {
			t.Fatalf("%s: %+v %v", direction, body, err)
		}
	}
	id, enabled, err := logs.StartObserved(ctx, Entry{}, Body{Data: []byte("12345"), Format: "json", State: "saved"}, 4)
	if err != nil || !enabled {
		t.Fatalf("start enabled: %v %v", enabled, err)
	}
	verify(id, "input", "too_large", "")
	verify(id, "output", "pending", "")
	if _, err := logs.DB.ExecContext(ctx, "UPDATE request_settings SET record_bodies=0"); err != nil {
		t.Fatal(err)
	}
	capture := NewCapture(enabled, 4)
	capture.Append([]byte("12"))
	capture.Append([]byte("34"))
	output := capture.Body("text/event-stream")
	finish(id, &output)
	verify(id, "output", "saved", "1234")
	disabled, enabled, err := logs.StartObserved(ctx, Entry{}, Body{Data: []byte("off"), Format: "json", State: "saved"}, 4)
	if err != nil || enabled {
		t.Fatalf("start disabled: %v %v", enabled, err)
	}
	finish(disabled, nil)
	verify(disabled, "input", "disabled", "")
	verify(disabled, "output", "disabled", "")
	if err := logs.DB.Transaction(ctx, func(tx *sql.Tx) error {
		_, err := Clear(ctx, tx, 0, time.Now().Add(time.Hour).UnixMilli())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := logs.DB.QueryRowContext(ctx, "SELECT count(*) FROM request_bodies").Scan(&count); err != nil || count != 0 {
		t.Fatalf("body rows after clear: %d %v", count, err)
	}
}
