package entstore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/account"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/run"
	"entgo.io/ent/dialect"
	"github.com/jackc/pgx/v5"
)

func TestStore(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		exerciseStore(t, Config{DataRoot: t.TempDir()}, dialect.SQLite)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := os.Getenv("TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		ctx := t.Context()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect to test PostgreSQL: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		name := "clara_test_" + strings.ToLower(rand.Text())
		identifier := pgx.Identifier{name}.Sanitize()
		if _, err := conn.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
			t.Fatalf("create isolated test schema: %v", err)
		}
		t.Cleanup(func() {
			ctx := context.Background()
			if _, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+identifier+" CASCADE"); err != nil {
				t.Errorf("remove test schema: %v", err)
			}
		})
		target, err := url.Parse(dsn)
		if err != nil {
			t.Fatal("TEST_POSTGRES_DSN must be a PostgreSQL URL")
		}
		params := target.Query()
		params.Set("search_path", name)
		target.RawQuery = params.Encode()
		exerciseStore(t, Config{DataRoot: t.TempDir(), DatabaseURL: target.String()}, dialect.Postgres)
	})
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
	exerciseIndexSearch(t, store)
	for _, id := range []string{"ordinary-1", "ordinary-2", "resident"} {
		kind := conversation.KindOrdinary
		if id == "resident" {
			kind = conversation.KindClara
		}
		if err := store.Conversation.Create().SetID(id).SetAccountID("owner").SetKind(kind).SetTitle(id).SetUpdatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	exerciseCommitOrder(t, store)
	if err := store.Conversation.Create().SetID("duplicate").SetAccountID("owner").SetKind(conversation.KindClara).SetTitle("duplicate").SetUpdatedAt(1).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("second resident conversation: %v", err)
	}
	for offset, state := range []run.State{run.StateCompleted, run.StateStopped, run.StateQueued} {
		if err := store.Run.Create().SetID(string(state)).SetConversationID("ordinary-1").SetSequence(int64(offset + 1)).SetKind(run.KindOrdinary).
			SetState(state).SetStartedAt(1).Exec(ctx); err != nil {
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
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	_, previous, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	_, alterErr := previous.ExecContext(ctx, "ALTER TABLE managed_models DROP COLUMN active")
	if err := errors.Join(alterErr, previous.Close()); err != nil {
		t.Fatalf("prepare previous schema: %v", err)
	}
	restarted, err := Initialize(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	settings, err := restarted.RequestSetting.Get(ctx, 1)
	if err != nil || settings.Days != 12 {
		t.Fatalf("settings after restart: %v (%v)", settings, err)
	}
	model, err := restarted.ManagedModel.Get(ctx, "demo")
	if err != nil || model.Active || model.Config != "{}" {
		t.Fatalf("retained model after automatic migration: %v (%v)", model, err)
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

func exerciseIndexSearch(t *testing.T, store *Store) {
	t.Helper()
	ctx := t.Context()
	if err := store.Account.Create().SetID("other").SetEmail("other@example.test").SetPasswordHash("demo").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Blob.Create().SetID("document").SetChecksum(1).SetSize(1).SetTouchedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.IndexDocument.Create().SetDigest("document").SetName("CAFÉ").SetDescription("").SetTags("[]").SetBody("文件，含 100% 的标记").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	add := func(owner, path string, digest bool) {
		t.Helper()
		builder := store.SpecialFile.Create().SetAccountID(owner).SetKind("index").SetPath([]byte(path)).SetMode(0).SetModifiedAt(1)
		if digest {
			builder.SetDigest("document")
		}
		if err := builder.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	add("owner", "/目录/子目录", false)
	add("owner", "/目录/子目录/草稿.md", true)
	add("owner", "/目录/标记_说明.md", true)
	add("owner", "/目录外/文件.md", true)
	add("other", "/目录/私有.md", true)
	longPath := "/目录/" + strings.Repeat("a", 4096-len("/目录/"))
	add("owner", longPath, true)
	for _, term := range []string{"café", "文件", "100%", "_"} {
		page, err := store.SearchIndex(ctx, "owner", "/目录/", "", term)
		want := 3
		if term == "_" {
			want = 1
		}
		if err != nil || len(page.Files) != want {
			t.Fatalf("search for %q = %d results, want %d (%v)", term, len(page.Files), want, err)
		}
	}
	for item := range 51 {
		add("owner", fmt.Sprintf("/目录/分页/%03d", item), false)
	}
	page, err := store.SearchIndex(ctx, "owner", "/目录/分页/", "", "")
	if err != nil || len(page.Files) != 50 || page.NextPath != "/目录/分页/049" {
		t.Fatalf("first index page = %d results with next path %q, %v", len(page.Files), page.NextPath, err)
	}
	page, err = store.SearchIndex(ctx, "owner", "/目录/分页/", page.NextPath, "")
	if err != nil || len(page.Files) != 1 || string(page.Files[0].Path) != "/目录/分页/050" || page.NextPath != "" {
		t.Fatalf("second index page = %d results with next path %q, %v", len(page.Files), page.NextPath, err)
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
