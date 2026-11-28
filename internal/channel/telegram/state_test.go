package telegram

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/secret"
	"clara-cloud/internal/testutil/postgresfixture"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram/updates"
)

func TestStateConfigChanges(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Options)
	}{
		{"API ID", func(o *Options) { o.APIID++ }},
		{"API hash", func(o *Options) { o.APIHash += "new" }},
		{"token for same bot", func(o *Options) { o.BotToken += "new" }},
		{"different bot", func(o *Options) { o.BotID, o.BotToken = 43, "43:other-token" }},
		{"disabled", func(o *Options) { o.BotToken = "" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			db, box, options := newStateTestStore(t, "")
			if err := db.ChannelBotState.Create().SetID("telegram:42").SetCursor("27").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			state := startTestState(t, db, box, options)
			if checkpoint, found, err := state.GetState(ctx, options.BotID); err != nil || found {
				t.Fatalf("legacy offset became a checkpoint: %+v, found=%v, err=%v", checkpoint, found, err)
			}
			sessionData := []byte("cached session\x00bytes")
			if err := state.StoreSession(ctx, sessionData); err != nil {
				t.Fatal(err)
			}
			if err := state.SetUserAccessHash(ctx, options.BotID, 11, 101); err != nil {
				t.Fatal(err)
			}
			if err := state.SetChannelAccessHash(ctx, options.BotID, 11, 102); err != nil {
				t.Fatal(err)
			}
			if err := state.SetState(ctx, options.BotID, updates.State{Pts: 31}); err != nil {
				t.Fatal(err)
			}
			if err := state.SetChannelPts(ctx, options.BotID, 11, 57); err != nil {
				t.Fatal(err)
			}
			for id, plaintext := range map[string]string{
				sessionKey:                         string(sessionData),
				configKey:                          state.fingerprint,
				peerKey(options.BotID, "user", 11): "101",
			} {
				row, err := db.ChannelBotState.Get(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := base64.RawStdEncoding.DecodeString(row.Cursor)
				if err != nil || bytes.Equal(raw, []byte(plaintext)) || row.Cursor == plaintext {
					t.Fatalf("cache row %s was not stored as encrypted data", id)
				}
			}

			same := options
			same.APIHash = " " + same.APIHash + "\n"
			same.BotToken = "\t" + same.BotToken + " "
			restarted := startTestState(t, db, box, same)
			if actual, err := restarted.LoadSession(ctx); err != nil || !bytes.Equal(actual, sessionData) {
				t.Fatalf("read after restarting with equivalent config: %q, %v", actual, err)
			}
			if err := restarted.SetChannelAccessHash(ctx, options.BotID, 11, 0); err != nil {
				t.Fatal(err)
			}
			if hash, found, err := restarted.GetChannelAccessHash(ctx, options.BotID, 11); err != nil || !found || hash != 102 {
				t.Fatalf("channel access hash after restart: %d, found=%v, err=%v", hash, found, err)
			}

			changed := options
			test.change(&changed)
			rotated := startTestState(t, db, box, changed)
			if _, err := rotated.LoadSession(ctx); !errors.Is(err, session.ErrNotFound) {
				t.Fatalf("stale login survived config change: %v", err)
			}
			if hash, found, err := rotated.GetUserAccessHash(ctx, options.BotID, 11); err != nil || found || hash != 0 {
				t.Fatalf("stale user access hash: %d, found=%v, err=%v", hash, found, err)
			}
			if hash, found, err := rotated.GetChannelAccessHash(ctx, options.BotID, 11); err != nil || !found || hash != 0 {
				t.Fatalf("missing channel should fall back to zero hash: %d, found=%v, err=%v", hash, found, err)
			}
			if rotated.fingerprint == "" {
				if count, err := db.ChannelBotState.Query().Where(stateIDHasPrefix(cacheRoot)).Count(ctx); err != nil || count != 0 {
					t.Fatalf("disabled cache has %d rows: %v", count, err)
				}
			}
			if checkpoint, found, err := rotated.GetState(ctx, options.BotID); err != nil || !found || checkpoint.Pts != 31 {
				t.Fatalf("config change removed common checkpoint: %+v, found=%v, err=%v", checkpoint, found, err)
			}
			if pts, found, err := rotated.GetChannelPts(ctx, options.BotID, 11); err != nil || !found || pts != 57 {
				t.Fatalf("config change removed channel checkpoint: %d, found=%v, err=%v", pts, found, err)
			}
			if other, found, err := rotated.GetState(ctx, options.BotID+1); err != nil || found {
				t.Fatalf("checkpoint crossed bot accounts: %+v, found=%v, err=%v", other, found, err)
			}
			if _, err := startTestState(t, db, box, options).LoadSession(ctx); !errors.Is(err, session.ErrNotFound) {
				t.Fatalf("switching back restored an invalidated login: %v", err)
			}
		})
	}
}

func TestStateResetAndCheckpointCancellation(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testStateResetAndCheckpointCancellation(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { testStateResetAndCheckpointCancellation(t, postgresfixture.DSN(t)) })
}

func TestStatePrepareRollbackKeepsSession(t *testing.T) {
	ctx := t.Context()
	db, box, options := newStateTestStore(t, "")
	state := startTestState(t, db, box, options)
	if err := state.StoreSession(ctx, []byte("cached login")); err != nil {
		t.Fatal(err)
	}
	options.APIID++
	changed := NewState(db, box, options)
	want := errors.New("startup migration failed after updating the cache")
	err := db.Write(ctx, func(tx *ent.Tx) error {
		if err := db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if err := changed.Prepare(ctx, tx); err != nil {
			return err
		}
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("unexpected transaction error: %v", err)
	}
	data, err := state.LoadSession(ctx)
	if err != nil || string(data) != "cached login" {
		t.Fatalf("rolled back startup changed the old cache: %q, %v", data, err)
	}
}

func testStateResetAndCheckpointCancellation(t *testing.T, dsn string) {
	ctx := t.Context()
	db, box, options := newStateTestStore(t, dsn)
	state := startTestState(t, db, box, options)
	botID := options.BotID
	if err := state.SetState(ctx, botID, updates.State{Pts: 2, Qts: 3, Date: 4, Seq: 5}); err != nil {
		t.Fatal(err)
	}
	var writes sync.WaitGroup
	for _, update := range []func() error{
		func() error { return state.SetPts(ctx, botID, 11) },
		func() error { return state.SetQts(ctx, botID, 12) },
		func() error { return state.SetDateSeq(ctx, botID, 13, 14) },
		func() error { return state.SetChannelPts(ctx, botID, 21, 15) },
		func() error { return state.SetChannelPts(ctx, botID, 22, 16) },
	} {
		writes.Go(func() {
			if err := update(); err != nil {
				t.Error(err)
			}
		})
	}
	writes.Wait()
	checkpoint := updates.State{Pts: 11, Qts: 12, Date: 13, Seq: 14}
	if got, found, err := state.GetState(ctx, botID); err != nil || !found || got != checkpoint {
		t.Fatalf("concurrent checkpoint writes lost updates: %+v, found=%v, err=%v", got, found, err)
	}
	if err := state.SetState(ctx, botID, checkpoint); err != nil {
		t.Fatal(err)
	}
	channels := map[int64]int{}
	if err := state.ForEachChannels(ctx, botID, func(_ context.Context, id int64, pts int) error {
		channels[id] = pts
		return nil
	}); err != nil || !maps.Equal(channels, map[int64]int{21: 15, 22: 16}) {
		t.Fatalf("common checkpoint update changed channel positions: %v, %v", channels, err)
	}
	if err := state.StoreSession(ctx, []byte(strings.Repeat("old session", 100))); err != nil {
		t.Fatal(err)
	}
	if err := state.SetUserAccessHash(ctx, botID, 22, 196); err != nil {
		t.Fatal(err)
	}
	if err := db.ChannelBotState.UpdateOneID(sessionKey).SetCursor("corrupted").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := state.LoadSession(ctx); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("corrupted session was not discarded: %v", err)
	}
	if hash, found, err := state.GetUserAccessHash(ctx, botID, 22); err != nil || found || hash != 0 {
		t.Fatalf("peer from corrupted session was not cleared: %d, found=%v, err=%v", hash, found, err)
	}
	if err := state.StoreSession(ctx, []byte("new session")); err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	run := state.ForRun(runCtx)
	written := make(chan struct{})
	finish := make(chan struct{})
	pending := make(chan error, 1)
	go func() {
		pending <- run.write(context.Background(), func(ctx context.Context, tx *ent.Tx) error {
			if err := storeValue(ctx, tx.ChannelBotState, channelKey(botID, 21), "99"); err != nil {
				return err
			}
			close(written)
			<-finish
			return nil
		})
	}()
	select {
	case <-written:
	case err := <-pending:
		t.Fatalf("could not start checkpoint transaction: %v", err)
	}
	stop()
	close(finish)
	if err := <-pending; !errors.Is(err, context.Canceled) {
		t.Fatalf("in-flight checkpoint commit was not fenced: %v", err)
	}
	for _, update := range []func() error{
		func() error { return run.SetPts(context.Background(), botID, 99) },
		func() error { return run.SetChannelPts(context.Background(), botID, 21, 99) },
		func() error { return run.StoreSession(context.Background(), []byte("stale session")) },
	} {
		if err := update(); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled run wrote storage: %v", err)
		}
	}
	if got, found, err := state.GetState(ctx, botID); err != nil || !found || got != checkpoint {
		t.Fatalf("canceled write changed checkpoint: %+v, found=%v, err=%v", got, found, err)
	}
	if pts, found, err := state.GetChannelPts(ctx, botID, 21); err != nil || !found || pts != 15 {
		t.Fatalf("canceled write changed channel position: %d, found=%v, err=%v", pts, found, err)
	}
	if data, err := state.LoadSession(ctx); err != nil || string(data) != "new session" {
		t.Fatalf("canceled run changed session: %q, %v", data, err)
	}
	if err := state.SetChannelAccessHash(ctx, botID, 21, 196); err != nil {
		t.Fatal(err)
	}
	if err := state.ClearPeers(ctx); err != nil {
		t.Fatal(err)
	}
	if hash, found, err := state.GetChannelAccessHash(ctx, botID, 21); err != nil || !found || hash != 0 {
		t.Fatalf("re-authorization left a stale channel hash: %d, found=%v, err=%v", hash, found, err)
	}
	if data, err := state.LoadSession(ctx); err != nil || string(data) != "new session" {
		t.Fatalf("clearing peer hashes changed the session: %q, %v", data, err)
	}
}

func newStateTestStore(t *testing.T, dsn string) (*entstore.Store, *secret.Box, Options) {
	t.Helper()
	db, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	key, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return db, key, Options{APIID: 1000, APIHash: strings.Repeat("a", 32), BotID: 42, BotToken: "42:fixture-token"}
}

func startTestState(t *testing.T, db *entstore.Store, box *secret.Box, options Options) *State {
	t.Helper()
	ctx := t.Context()
	state := NewState(db, box, options)
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if err := db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		return state.Prepare(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	return state
}
