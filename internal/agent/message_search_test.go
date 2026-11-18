package agent

import (
	"slices"
	"testing"

	"clara-cloud/ent/conversation"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil"
	"clara-cloud/internal/testutil/postgresfixture"
)

func TestRecallAroundBindings(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			store := openAgentFeatureTestStore(t, backend)
			for _, owner := range []string{"one", "two"} {
				if err := testutil.Account(ctx, store, owner, owner+"@test.local"); err != nil {
					t.Fatal(err)
				}
				if err := store.Conversation.Create().SetID(owner + "-chat").SetAccountID(owner).
					SetTitle("Fixture").SetKind(conversation.KindOrdinary).SetUpdatedAt(1).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			for _, fixture := range []struct{ key, chat, channel, body string }{
				{"first", "one-chat", "web", "first 100%_ready"},
				{"middle", "one-chat", "web", "ordinary message"},
				{"external", "one-chat", "telegram", "external 100%_ready"},
				{"foreign", "two-chat", "web", "foreign 100%_ready"},
				{"last", "one-chat", "web", "last 100%_ready"},
				{"wildcard", "one-chat", "web", "100XXready"},
			} {
				if err := store.Message.Create().SetKey(fixture.key).SetConversationID(fixture.chat).SetTurnID("").
					SetChannelID(fixture.channel).SetRole("user").SetBody(fixture.body).SetCreatedAt(1).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			service := &Service{DB: store}
			for _, test := range []struct {
				name, keyword string
				want          []string
				more          bool
			}{
				{"without keyword", "", []string{"middle", "last"}, true},
				{"with keyword", "100%_ready", []string{"first", "last"}, false},
			} {
				t.Run(test.name, func(t *testing.T) {
					page, err := service.Recall(t.Context(), "one", "one-chat", MessageSearch{
						Around: 4, Limit: 2, Owner: "one-chat", Channel: "web", Query: test.keyword,
					})
					if err != nil {
						t.Fatal(err)
					}
					var keys []string
					for _, row := range page.Messages {
						keys = append(keys, row.ID)
					}
					if !slices.Equal(keys, test.want) || page.HasMore != test.more {
						t.Fatalf("recall keys=%v hasMore=%t, want %v and %t", keys, page.HasMore, test.want, test.more)
					}
				})
			}
		})
	}
}

func openAgentFeatureTestStore(t *testing.T, backend string) *entstore.Store {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	var store *entstore.Store
	var err error
	if backend == "postgres" {
		store, err = entstore.Initialize(ctx, entstore.Config{DataRoot: root, DatabaseURL: postgresfixture.DSN(t)})
	} else {
		store, err = testutil.Open(ctx, root)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
