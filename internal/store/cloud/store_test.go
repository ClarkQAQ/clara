package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/testutil/postgresfixture"

	"entgo.io/ent/dialect"
)

func TestStore(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		exerciseStore(t, Config{DataRoot: t.TempDir()}, dialect.SQLite)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		exerciseStore(t, Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)}, dialect.Postgres)
	})
}

func TestStoreEntLogLevels(t *testing.T) {
	for _, level := range []slog.Level{slog.LevelDebug, slog.LevelInfo} {
		t.Run(level.String(), func(t *testing.T) {
			var output bytes.Buffer
			previousLogger, previousWriter, previousFlags := slog.Default(), log.Writer(), log.Flags()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: level, AddSource: true})))
			t.Cleanup(func() {
				slog.SetDefault(previousLogger)
				log.SetOutput(previousWriter)
				log.SetFlags(previousFlags)
			})

			ctx := t.Context()
			store, err := Initialize(ctx, Config{DataRoot: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if _, err := store.Installation.Get(ctx, installationID); err != nil {
				t.Fatal(err)
			}

			if level == slog.LevelInfo {
				if output.Len() != 0 {
					t.Fatalf("unexpected Ent logs at info level: %s", &output)
				}
				return
			}

			const runID = "debug-checkpoint"
			payload := bytes.Repeat([]byte{0, 253, 255, 17}, 4096)
			if err := store.Account.Create().SetID("owner").SetEmail("debug@example.test").SetPasswordHash("demo").SetCreatedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := store.Conversation.Create().SetID("chat").SetAccountID("owner").SetKind(conversation.KindOrdinary).SetTitle("chat").SetUpdatedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := store.Run.Create().SetID(runID).SetConversationID("chat").SetSequence(1).SetKind(run.KindOrdinary).
				SetState(run.StateRunning).SetStartedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			var updateLine, txQueryLine int
			if err := store.Write(ctx, func(tx *ent.Tx) error {
				_, _, updateLine, _ = runtime.Caller(0)
				if err := tx.Run.Update().Where(run.IDEQ(runID)).SetCheckpoint(payload).Exec(ctx); err != nil {
					return err
				}
				_, _, txQueryLine, _ = runtime.Caller(0)
				_, err := tx.Run.Query().Where(run.CheckpointEQ(payload), run.IDEQ(runID)).Only(ctx)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			_, file, queryLine, _ := runtime.Caller(0)
			saved, err := store.Run.Query().Where(run.CheckpointEQ(payload), run.IDEQ(runID)).Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(saved.Checkpoint, payload) {
				t.Fatal("database checkpoint differs from the bound bytes")
			}

			wantArgs := fmt.Sprintf("args=[<%d bytes> %s]", len(payload), runID)
			wantCallLines := map[string]int{
				"driver.Query: query=SELECT": queryLine + 1,
				").Query: query=SELECT":      txQueryLine + 1,
				").Exec: query=UPDATE":       updateLine + 1,
			}
			var messages strings.Builder
			decoder := json.NewDecoder(&output)
			for {
				var record struct {
					Level     string        `json:"level"`
					Component string        `json:"component"`
					Message   string        `json:"msg"`
					Duration  time.Duration `json:"duration"`
					Source    slog.Source   `json:"source"`
				}
				err := decoder.Decode(&record)
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if record.Level != "DEBUG" || record.Component != "ent" {
					t.Fatalf("unexpected Ent log attributes: %v", record)
				}
				messages.WriteString(record.Message + "\n")
				if !strings.Contains(record.Message, wantArgs) {
					continue
				}
				for operation, wantLine := range wantCallLines {
					if !strings.Contains(record.Message, operation) {
						continue
					}
					if record.Duration <= 0 {
						t.Errorf("Ent %q duration = %s, want a positive duration", operation, record.Duration)
					}
					if record.Source.File != file || record.Source.Line != wantLine ||
						!strings.Contains(record.Source.Function, ".TestStoreEntLogLevels") {
						t.Errorf("Ent %q source = %+v, want %s:%d in TestStoreEntLogLevels", operation, record.Source, file, wantLine)
					}
					delete(wantCallLines, operation)
				}
			}
			logs := messages.String()
			for _, want := range []string{"driver.Query: query=SELECT", "args=[" + installationID + "]", "driver.BeginTx(", "): committed"} {
				if !strings.Contains(logs, want) {
					t.Errorf("Ent debug logs missing %q", want)
				}
			}
			if strings.Contains(logs, "[0 253 255 17 0 253 255 17 ") {
				t.Error("Ent debug logs contain raw checkpoint bytes")
			}
			for operation := range wantCallLines {
				t.Errorf("Ent debug logs missing %q on %q", wantArgs, operation)
			}
		})
	}
}

func TestPostgreSQLServerLock(t *testing.T) {
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)}
	ctx := t.Context()
	server, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	second := cfg
	second.DataRoot = t.TempDir()
	if duplicate, err := InitializeServer(ctx, second); !errors.Is(err, ErrDatabaseInUse) {
		if duplicate != nil {
			_ = duplicate.Close()
		}
		t.Fatalf("simultaneous server returned %v", err)
	}
	admin, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := InitializeServer(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
}

func exerciseStore(t *testing.T, cfg Config, wantDialect string) {
	t.Helper()
	ctx := t.Context()
	if opened, err := Open(ctx, cfg); err == nil {
		_ = opened.Close()
		t.Fatal("Open initialized an empty database")
	}
	store, err := Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if store.Dialect() != wantDialect {
		t.Fatalf("dialect = %q, want %q", store.Dialect(), wantDialect)
	}
	defaults, err := store.RequestSetting.Get(ctx, 1)
	if err != nil || defaults.Days != 30 || !defaults.RecordBodies {
		t.Fatalf("default request settings: %v (%v)", defaults, err)
	}
	if err := store.RequestSetting.UpdateOneID(1).SetDays(12).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ManagedModel.Create().SetID("demo").SetConfig("{}").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Account.Create().SetID("owner").SetEmail("test@example.test").SetPasswordHash("demo").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.AccountPreference.Create().SetAccountID("owner").SetCalendarTimezone("UTC").SetCalendarVersion(2).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"ordinary-1", "ordinary-2", "resident"} {
		kind := conversation.KindOrdinary
		if id == "resident" {
			kind = conversation.KindClara
		}
		if err := store.Conversation.Create().SetID(id).SetAccountID("owner").SetKind(kind).SetTitle(id).SetUpdatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	store.Conversation.UpdateOneID("ordinary-1").SetRuntimeMode("ultra").SetReasoningEffort("low").ExecX(ctx)
	store.Conversation.UpdateOneID("ordinary-2").SetRuntimeMode("persistent").ExecX(ctx)
	store.Submission.Create().SetKey("queued-input").SetConversationID("ordinary-1").SetMode(submission.ModeQueue).
		SetStatus(submission.StatusQueued).SetRuntimeMode("ultra").SetBody("queued").SetCreatedAt(1).ExecX(ctx)
	exerciseCommitOrder(t, store)
	if err := store.Conversation.Create().SetID("duplicate").SetAccountID("owner").SetKind(conversation.KindClara).SetTitle("duplicate").SetUpdatedAt(1).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("second resident conversation: %v", err)
	}
	for offset, state := range []run.State{run.StateCompleted, run.StateStopped, run.StateQueued} {
		if err := store.Run.Create().SetID(string(state)).SetConversationID("ordinary-1").SetSequence(int64(offset + 1)).SetKind(run.KindOrdinary).
			SetState(state).SetStartedAt(1).SetRuntimeMode("ultra").Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Run.Create().SetID("duplicate").SetConversationID("ordinary-1").SetSequence(4).SetKind(run.KindOrdinary).
		SetState(run.StateRunning).SetStartedAt(1).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("second active run: %v", err)
	}
	rollback := errors.New("rollback")
	if err := store.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.Account.DeleteOneID("owner").Exec(ctx); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("write rollback = %v", err)
	}
	if err := store.Read(ctx, func(tx *ent.Tx) error {
		owner, err := tx.Account.Query().Where(account.IDEQ("owner")).Only(ctx)
		if err != nil {
			return err
		}
		if count, err := owner.QueryConversations().Count(ctx); err != nil || count != 3 {
			t.Fatalf("conversations after rollback = %d, %v", count, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	store.ChannelDelivery.Create().SetID("batch").SetSequence(1).SetBindingID("binding").SetTurnID("completed").
		SetCredential([]byte("fixture")).SetReplyKey("").SetBody("reply").SetState("interrupted").SetProgress(1).ExecX(ctx)
	store.Delegation.Create().SetID("dispatch").SetSourceAgentID("resident").SetSourceRunID("source").SetCallID("call").
		SetRequestHash("request").SetTargetID("ordinary-1").SetTargetTitle("Work").SetMessageID("input").SetCreatedAt(1).ExecX(ctx)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	_, previous, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"ALTER TABLE managed_models DROP COLUMN active",
		"ALTER TABLE account_preferences DROP COLUMN locale",
		"ALTER TABLE account_preferences DROP COLUMN locale_version",
		"ALTER TABLE channel_deliveries DROP COLUMN interruption",
		"DROP TABLE delegation_reports",
		"ALTER TABLE delegations DROP COLUMN assignment",
		"ALTER TABLE delegations DROP COLUMN superseded_by",
		"ALTER TABLE messages DROP COLUMN delegation_receipt",
		"ALTER TABLE resident_agents DROP COLUMN tick_local_sequence",
		"ALTER TABLE resident_agents DROP COLUMN tick_regular_at",
		"ALTER TABLE runs DROP COLUMN waiting_device_id",
		"ALTER TABLE runs DROP COLUMN waiting_device_session",
	} {
		if _, err := previous.ExecContext(ctx, statement); err != nil {
			t.Fatalf("prepare previous schema: %v", errors.Join(err, previous.Close()))
		}
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	batch := restarted.ChannelDelivery.GetX(ctx, "batch")
	if batch.State != "interrupted" || batch.Progress != 1 || batch.Interruption != 0 {
		t.Fatalf("interrupted batch after migration: %+v", batch)
	}
	dispatch := restarted.Delegation.GetX(ctx, "dispatch")
	if dispatch.Status != "pending" || dispatch.Assignment != nil || dispatch.SupersededBy != "" || dispatch.QueryReports().ExistX(ctx) {
		t.Fatalf("legacy dispatch after migration: %+v", dispatch)
	}
	swarm := restarted.Conversation.GetX(ctx, "ordinary-1")
	if swarm.RuntimeMode != "swarm" || swarm.ReasoningEffort != "low" || restarted.Conversation.GetX(ctx, "ordinary-2").RuntimeMode != "persistent" ||
		restarted.Submission.Query().OnlyX(ctx).RuntimeMode != "swarm" || restarted.Run.Query().Where(run.RuntimeModeNEQ("swarm")).ExistX(ctx) {
		t.Fatal("reasoning mode migration lost saved, queued or historical selections")
	}
	queued := restarted.Run.GetX(ctx, "queued")
	if queued.WaitingDeviceID != "" || queued.WaitingDeviceSession != "" {
		t.Fatalf("unexpected device wait after migration: %+v", queued)
	}
	settings, err := restarted.RequestSetting.Get(ctx, 1)
	if err != nil || settings.Days != 12 {
		t.Fatalf("settings after restart: %v (%v)", settings, err)
	}
	model, err := restarted.ManagedModel.Get(ctx, "demo")
	if err != nil || model.Active || model.Config != "{}" {
		t.Fatalf("retained model after automatic migration: %v (%v)", model, err)
	}
	preferences, err := restarted.AccountPreference.Query().Only(ctx)
	if err != nil || preferences.Locale != "" || preferences.LocaleVersion != 0 || preferences.CalendarTimezone != "UTC" || preferences.CalendarVersion != 2 {
		t.Fatalf("account preferences after automatic migration: %v (%v)", preferences, err)
	}
	admin, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if err := admin.Account.DeleteOneID("owner").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if count, err := restarted.Run.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("runs after owner deletion = %d, %v", count, err)
	}
	if err := restarted.Conversation.Create().SetID("orphan").SetAccountID("owner").SetKind(conversation.KindOrdinary).SetTitle("orphan").SetUpdatedAt(1).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("orphan conversation: %v", err)
	}
}

func exerciseCommitOrder(t *testing.T, store *Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wake, stopWatching := store.WatchTimeline("ordinary-1")
	defer stopWatching()
	accountWake, stopActivity := store.WatchAccountActivity("owner")
	defer stopActivity()
	otherWake, stopOther := store.WatchAccountActivity("other")
	defer stopOther()
	rollback := errors.New("discard event")
	appendEvent := func(tx *ent.Tx) (*ent.Event, error) {
		return store.AppendTimeline(ctx, tx, TimelineEvent{ConversationID: "ordinary-1", Kind: "test", CreatedAt: 1})
	}
	if err := store.Write(ctx, func(tx *ent.Tx) error {
		if _, err := appendEvent(tx); err != nil {
			return err
		}
		store.NotifyAccountActivityAfterCommit(tx, "owner")
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rollback test: %v", err)
	}
	select {
	case <-wake:
		t.Fatal("timeline was notified about rollback")
	case <-accountWake:
		t.Fatal("account activity was notified about rollback")
	default:
	}

	locked := make(chan int64, 1)
	release := make(chan struct{})
	unlock := sync.OnceFunc(func() { close(release) })
	defer unlock()
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- store.Write(ctx, func(tx *ent.Tx) error {
			row, err := appendEvent(tx)
			if err != nil {
				return err
			}
			store.NotifyAccountActivityAfterCommit(tx, "owner")
			locked <- row.ID
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	var firstID int64
	select {
	case firstID = <-locked:
	case err := <-firstDone:
		t.Fatalf("first writer: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := store.Read(ctx, func(tx *ent.Tx) error {
		count, err := tx.Event.Query().Count(ctx)
		if err == nil && count != 0 {
			return fmt.Errorf("uncommitted events were visible: %d", count)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	secondDone := make(chan error, 1)
	var secondID int64
	go func() {
		secondDone <- store.Write(ctx, func(tx *ent.Tx) error {
			row, err := appendEvent(tx)
			if err == nil {
				secondID = row.ID
			}
			return err
		})
	}()
	select {
	case err := <-secondDone:
		t.Fatalf("second writer overtook the first: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	unlock()
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	if secondID <= firstID {
		t.Fatalf("cursor order = %d, %d", firstID, secondID)
	}
	select {
	case <-wake:
	default:
		t.Fatal("timeline did not wake after commit")
	}
	select {
	case <-accountWake:
	default:
		t.Fatal("account did not wake after commit")
	}
	select {
	case <-otherWake:
		t.Fatal("activity escaped the account scope")
	default:
	}
}

func TestInitializeDoesNotTouchLegacyFiles(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "conversations.sqlite3")
	if err := os.WriteFile(old, []byte("legacy database"), 0600); err != nil {
		t.Fatal(err)
	}
	if db, err := Initialize(t.Context(), Config{DataRoot: root}); err == nil {
		_ = db.Close()
		t.Fatal("legacy data directory was accepted")
	}
	raw, err := os.ReadFile(old)
	if err != nil || string(raw) != "legacy database" {
		t.Fatalf("legacy database changed: %q, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(root, SQLiteFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected new SQLite file: %v", err)
	}
}

func TestInvalidPostgresURLDoesNotFallback(t *testing.T) {
	root := t.TempDir()
	if db, err := Initialize(t.Context(), Config{DataRoot: root, DatabaseURL: "sqlite://ignored"}); err == nil {
		_ = db.Close()
		t.Fatal("invalid DATABASE_URL was accepted")
	}
	if _, err := os.Stat(filepath.Join(root, SQLiteFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected SQLite fallback: %v", err)
	}
}

func TestPreviousFileLayoutIsNeverAltered(t *testing.T) {
	for _, backend := range []string{dialect.SQLite, dialect.Postgres} {
		t.Run(backend, func(t *testing.T) {
			cfg := Config{DataRoot: t.TempDir()}
			if backend == dialect.Postgres {
				cfg.DatabaseURL = postgresfixture.DSN(t)
			}
			_, pool, err := connect(cfg.DataRoot, cfg.DatabaseURL, true)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			ctx := t.Context()
			if _, err := pool.ExecContext(ctx, "CREATE TABLE files (kind TEXT)"); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.ExecContext(ctx, "INSERT INTO files(kind) VALUES ('legacy')"); err != nil {
				t.Fatal(err)
			}
			store, err := Initialize(ctx, cfg)
			if err == nil {
				store.Close()
				t.Fatal("initialized over a previous file layout")
			}
			if !strings.Contains(err.Error(), "incompatible files layout") {
				t.Fatal(err)
			}
			var kind string
			if err := pool.QueryRowContext(ctx, "SELECT kind FROM files").Scan(&kind); err != nil || kind != "legacy" {
				t.Fatalf("previous data changed %s, %v", kind, err)
			}
			if rows, err := pool.QueryContext(ctx, "SELECT namespace FROM files"); err == nil {
				rows.Close()
				t.Fatal("partially upgraded files table")
			}
		})
	}
}
