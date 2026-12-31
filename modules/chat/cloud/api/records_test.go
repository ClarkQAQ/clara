package chatapi

import (
	"encoding/json"
	"testing"

	"clara/ent/cloud/conversation"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestRecordConversations(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			ctx := t.Context()
			cfg := store.Config{DataRoot: t.TempDir()}
			if dialect == "postgres" {
				cfg.DatabaseURL = postgresfixture.DSN(t)
			}
			db, err := store.Initialize(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, id := range []string{"one", "two"} {
				if err := testutil.Account(ctx, db, id, id+"@test.local"); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []string{"a", "b", "archived", "temp", "other", "ordinary"} {
				owner := "one"
				if id == "other" {
					owner = "two"
				}
				key := "A"
				if id == "b" {
					key = "B"
				}
				meta, _ := json.Marshal(map[string]any{"context": map[string]any{"kind": "record", "reference": map[string]string{"recordId": key, "kind": "doc"}}})
				if id == "ordinary" {
					meta = []byte("{}")
				}
				db.Conversation.Create().SetID(id).SetTitle(id).SetKind(conversation.KindOrdinary).SetAccountID(owner).SetTemporary(id == "temp").SetArchived(id == "archived").SetUpdatedAt(1).SetMeta(meta).SaveX(ctx)
			}
			db.Message.Create().SetConversationID("ordinary").SetTurnID("t").SetKey("m").SetRole("user").SetBody("text").SetKnowledgeContext(json.RawMessage(`{"recordId":"A","kind":"doc"}`)).SetCreatedAt(1).SaveX(ctx)
			rows, err := recordConversations(ctx, db.Client, "one", map[string]string{"recordId": "A", "kind": "doc"})
			if err != nil || len(rows) != 2 || rows[0].ID != "a" || rows[1].ID != "ordinary" {
				t.Fatalf("%v %v", rows, err)
			}
		})
	}
}
