package chatapi

import (
	"encoding/json"
	"slices"
	"testing"

	"clara/ent/cloud/conversation"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/submission"
	"clara/internal/selected/chat/cloud/records"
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
			for _, id := range []string{"a", "b", "archived", "temp", "other", "ordinary", "legacy", "partial", "linked", "queued", "steering", "removed"} {
				owner := "one"
				if id == "other" {
					owner = "two"
				}
				key := "A"
				if id == "b" {
					key = "B"
				}
				meta, _ := json.Marshal(map[string]any{"context": map[string]any{"kind": "record", "reference": map[string]string{"recordId": key, "kind": "doc"}}})
				switch id {
				case "legacy", "other", "archived", "temp":
					meta = []byte(`{"context":{"recordId":"A","kind":"doc"}}`)
				case "partial":
					meta = []byte(`{"context":{"recordId":"A","kind":"folder"}}`)
				case "ordinary", "linked", "queued", "steering", "removed":
					meta = []byte("{}")
				}
				db.Conversation.Create().SetID(id).SetTitle(id).SetKind(conversation.KindOrdinary).SetAccountID(owner).SetTemporary(id == "temp").SetArchived(id == "archived").SetUpdatedAt(1).SetMeta(meta).SaveX(ctx)
			}
			db.Message.Create().SetConversationID("ordinary").SetTurnID("t").SetKey("m").SetRole("user").SetBody("text").SetKnowledgeContext(json.RawMessage(`{"recordId":"A","kind":"doc"}`)).SetCreatedAt(1).SaveX(ctx)
			for _, status := range []submission.Status{submission.StatusQueued, submission.StatusSteering, submission.StatusRemoved} {
				id := string(status)
				db.Submission.Create().SetConversationID(id).SetKey(id).SetRole("user").SetBody("text").SetMode(submission.ModeQueue).
					SetStatus(status).SetCreatedAt(1).SetKnowledgeContext(json.RawMessage(`{"recordId":"A","kind":"doc"}`)).SaveX(ctx)
			}
			fields := map[string]string{"recordId": "A", "kind": "doc"}
			check := func(hooks records.Hooks, want ...string) {
				t.Helper()
				rows, err := recordConversations(ctx, db.Client, "one", fields, hooks)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, row := range rows {
					got = append(got, row.ID)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("records = %v, want %v", got, want)
				}
			}
			check(records.Hooks{}, "a", "ordinary", "queued", "steering")
			check(records.Hooks{Match: func(account string, fields map[string]string) predicate.Conversation {
				if account != "one" {
					t.Fatalf("unexpected account %q", account)
				}
				return conversation.Or(records.Match(conversation.FieldMeta, fields, "context"), conversation.IDEQ("linked"))
			}}, "a", "legacy", "linked", "ordinary", "queued", "steering")
		})
	}
}
