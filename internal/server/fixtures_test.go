package server

import (
	"context"
	"strconv"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/run"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil"
	"clara-cloud/internal/testutil/postgresfixture"
)

func forEachServerDatabase(t *testing.T, check func(*testing.T, *entstore.Store)) {
	t.Helper()
	t.Run("SQLite", func(t *testing.T) {
		store, err := testutil.Open(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		check(t, store)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		store, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		check(t, store)
	})
}

func seedServerAccount(t *testing.T, ctx context.Context, store *entstore.Store, email string, admin bool) *ent.Account {
	t.Helper()
	id := "account_" + email
	if err := testutil.Account(ctx, store, id, email); err != nil {
		t.Fatal(err)
	}
	if admin {
		if err := store.Account.UpdateOneID(id).SetAdmin(true).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return &ent.Account{ID: id, Email: email, Admin: admin}
}

func testRun(client *ent.RunClient, chat *ent.Conversation, key string, state run.State, startedAt, sequence int64) *ent.RunCreate {
	return client.Create().SetID(key).SetConversationID(chat.ID).SetState(state).
		SetKind(run.Kind(chat.Kind)).SetStartedAt(startedAt).SetSequence(sequence)
}

func seedUserMessages(t *testing.T, ctx context.Context, client *ent.MessageClient, chat, prefix, body string, count int, start int64) {
	t.Helper()
	builders := make([]*ent.MessageCreate, 0, count)
	for n := 1; n <= count; n++ {
		builders = append(builders, client.Create().SetKey(prefix+strconv.Itoa(n)).SetConversationID(chat).
			SetRole("user").SetTurnID("").SetBody(body).SetCreatedAt(start+int64(n)))
	}
	if err := client.CreateBulk(builders...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
}
