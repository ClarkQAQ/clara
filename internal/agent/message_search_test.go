package agent

import (
	"slices"
	"testing"

	"clara-cloud/ent/conversation"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil"
	"clara-cloud/internal/testutil/postgresfixture"
)

func TestRecallPublishesAttachmentPathsOnlyAfterDelivery(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	other := ordinaryTest(t, s)
	const path = "/not-yet-published.txt"
	if err := s.Blobs.Write(ctx, "one", path, []byte("pending"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Paths: []string{path}, Mode: "steer", RequestID: "attachment-visibility"}); err != nil {
		t.Fatal(err)
	}
	search := MessageSearch{Scope: "all", Query: "not-yet-published.txt"}
	if result, err := s.Recall(ctx, "one", other.ID, search); err != nil || len(result.Messages) != 0 {
		t.Fatalf("recall before delivery: %+v, %v", result, err)
	}
	j := nextJob(t, s, chat.ID)
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	if result, err := s.Recall(ctx, "one", other.ID, search); err != nil || len(result.Messages) != 1 ||
		result.Messages[0].Attachment == nil || result.Messages[0].Attachment.Path == "" {
		t.Fatalf("recall after delivery: %+v, %v", result, err)
	}
}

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
