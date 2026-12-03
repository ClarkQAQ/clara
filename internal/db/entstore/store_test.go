package entstore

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

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/run"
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
	if err := store.IndexDocument.Create().SetDigest("document").SetName("CAFÉ").SetDescription("").SetTags("[]").SetBody("\u6587\u4ef6\uff0c\u542b 100% \u548c %_! \u6807\u8bb0").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	add := func(owner, path string, digest bool) {
		t.Helper()
		builder := store.File.Create().SetAccountID(owner).SetKind("index").SetPath([]byte(path)).SetMode(0).SetModifiedAt(1)
		if digest {
			builder.SetDigest("document")
		}
		if err := builder.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	add("owner", "/\u76ee\u5f55.md", false)
	add("owner", "/\u76ee\u5f55/\u5b50\u76ee\u5f55/\u8349\u7a3f.md", true)
	add("owner", "/\u6807\u8bb0_\u8bf4\u660e.MD", true)
	add("owner", "/\u6587\u4ef6.md", true)
	add("owner", "/\u9519\u8bef.txt", true)
	add("other", "/\u79c1\u6709.md", true)
	longPath := "/" + strings.Repeat("a", 4096-len("/.md")) + ".md"
	add("owner", longPath, true)
	for term, want := range map[string]int{"café": 3, "\u6587\u4ef6": 3, "100%": 3, "!": 3, "%_!": 3, "%_!!": 0, "\u6807\u8bb0_": 1} {
		page, err := store.SearchIndex(ctx, "owner", "/", "", term)
		if err != nil || len(page.Files) != want {
			t.Fatalf("search for %q = %d results, want %d (%v)", term, len(page.Files), want, err)
		}
		page, err = store.SearchRankedIndex(ctx, "owner", "/", "", term, 0)
		if err != nil || len(page.Files) != want {
			t.Fatalf("ranked search for %q = %d results, want %d (%v)", term, len(page.Files), want, err)
		}
	}
	page, err := store.ListIndexPage(ctx, "owner", "", 2)
	if err != nil || len(page.Files) != 2 || page.NextPath != "/\u6587\u4ef6.md" {
		t.Fatalf("first index page = %d results with next path %q, %v", len(page.Files), page.NextPath, err)
	}
	for _, node := range page.Files {
		document := node.Edges.Blob.Edges.IndexDocuments
		if document == nil || document.Name != "CAFÉ" || document.Body != "" || document.SearchBody != "" {
			t.Fatalf("metadata-only listing returned %+v", document)
		}
	}
	page, err = store.ListIndexPage(ctx, "owner", page.NextPath, 2)
	if err != nil || len(page.Files) != 1 || string(page.Files[0].Path) != "/\u6807\u8bb0_\u8bf4\u660e.MD" || page.NextPath != "" {
		t.Fatalf("second index page = %d results with next path %q, %v", len(page.Files), page.NextPath, err)
	}
	exerciseRankedIndexSearch(t, store)
}

func exerciseRankedIndexSearch(t *testing.T, store *Store) {
	t.Helper()
	ctx := t.Context()
	add := func(owner, path, title, description, tags, body string) {
		t.Helper()
		digest := owner + path
		if err := store.Blob.Create().SetID(digest).SetChecksum(1).SetSize(1).SetTouchedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if title != "" || description != "" || tags != "" || body != "" {
			if err := store.IndexDocument.Create().SetDigest(digest).SetName(title).SetDescription(description).
				SetTags(tags).SetBody(body).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.File.Create().SetAccountID(owner).SetKind("index").SetPath([]byte(path)).SetDigest(digest).
			SetMode(0).SetModifiedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}

	const prefix = "/"
	const term = "  CAF\u00c9\u8bb0\u5fc6  "
	const match = "caf\u00e9\u8bb0\u5fc6"
	const exact = prefix + "z-\u5b8c\u6574\u6807\u9898.md"
	const partial = prefix + "y-\u90e8\u5206\u6807\u9898.md"
	const pathMatch = prefix + "x-" + match + ".md"
	const description = prefix + "w-\u63cf\u8ff0.md"
	const tags = prefix + "v-\u6807\u7b7e.md"
	add("owner", exact, "CAF\u00c9\u8bb0\u5fc6", match, `["`+match+`"]`, match)
	add("owner", partial, "\u5173\u4e8e"+match, "", "[]", "")
	add("owner", pathMatch, "", "", "", "")
	add("owner", description, "", match, "[]", "")
	add("owner", tags, "", "", `["`+match+`"]`, "")
	add("other", prefix+"private.md", match, "", "[]", "")
	add("owner", "/\u6392\u5e8f\u5916/other.md", match, "", "[]", "")
	add("owner", prefix+"absent.md", "\u4e0e\u641c\u7d22\u65e0\u5173", "", "[]", "")
	if err := store.File.Create().SetAccountID("owner").SetKind("index").SetPath([]byte(prefix + match)).
		SetMode(0).SetModifiedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	want := []string{exact, partial, pathMatch}
	for i := range MaxIndexPageSize - 5 {
		path := fmt.Sprintf("%su-\u63cf\u8ff0-%02d.md", prefix, i)
		add("owner", path, "", match, "[]", "")
		want = append(want, path)
	}
	want = append(want, tags, description)
	for i := range MaxIndexPageSize + 1 {
		path := fmt.Sprintf("%sa-\u6b63\u6587-%02d.md", prefix, i)
		add("owner", path, "", "", "[]", match)
		want = append(want, path)
	}

	var after string
	var afterRank int
	for i, nextRank := range []int{2, 1, 0} {
		page, err := store.SearchRankedIndex(ctx, "owner", prefix, after, term, afterRank)
		if err != nil {
			t.Fatal(err)
		}
		end := min((i+1)*MaxIndexPageSize, len(want))
		expected := want[i*MaxIndexPageSize : end]
		if len(page.Files) != len(expected) || page.NextRank != nextRank {
			t.Fatalf("ranked page %d has %d results and next rank %d, want %d and %d", i, len(page.Files), page.NextRank, len(expected), nextRank)
		}
		for j, file := range page.Files {
			if string(file.Path) != expected[j] {
				t.Fatalf("ranked page %d result %d = %q, want %q", i, j, file.Path, expected[j])
			}
			if file.Edges.Blob == nil || (expected[j] != pathMatch && file.Edges.Blob.Edges.IndexDocuments == nil) {
				t.Fatalf("ranked result %q was not loaded with its document", file.Path)
			}
		}
		var nextPath string
		if nextRank != 0 {
			nextPath = want[end-1]
		}
		if page.NextPath != nextPath {
			t.Fatalf("ranked page %d next path = %q, want %q", i, page.NextPath, nextPath)
		}
		after, afterRank = page.NextPath, page.NextRank
	}
	for _, cursor := range []struct {
		path string
		rank int
	}{{"", 1}, {exact, 0}, {exact, MaxIndexRank + 1}, {"/other/path.md", 1}, {prefix, 1}} {
		if _, err := store.SearchRankedIndex(ctx, "owner", prefix, cursor.path, term, cursor.rank); err == nil {
			t.Errorf("accepted invalid ranked cursor %+v", cursor)
		}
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
