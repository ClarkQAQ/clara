package agent

import (
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/conversation"
	"clara-cloud/internal/testutil"
)

func TestChannelReplyKeyUsesMessageSequence(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			store := openAgentFeatureTestStore(t, backend)
			if err := testutil.Account(ctx, store, "owner", "owner@test.local"); err != nil {
				t.Fatal(err)
			}
			if err := store.Conversation.Create().SetID("clara").SetAccountID("owner").SetTitle("Clara").
				SetKind(conversation.KindClara).SetUpdatedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := store.ChannelBinding.Create().SetID("binding").SetAccountID("owner").
				SetPlatform(channelbinding.PlatformWecom).SetPeer("peer").SetEnabled(true).
				SetCredentialHash("credential-hash").SetCredential([]byte{1}).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			var messages []*ent.Message
			for _, key := range []string{"first", "second"} {
				row, err := store.Message.Create().SetKey(key).SetConversationID("clara").SetTurnID("").
					SetRole("channel").SetBody(key).SetCreatedAt(1).Save(ctx)
				if err != nil {
					t.Fatal(err)
				}
				messages = append(messages, row)
			}
			// Insert channel inputs in reverse order so their own IDs cannot determine the reply target.
			for i := len(messages) - 1; i >= 0; i-- {
				row := messages[i]
				if err := store.ChannelInput.Create().SetBindingID("binding").
					SetMessageID(row.ID).SetReplyKey(row.Key + "-reply").Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			for _, test := range []struct{ requested, want string }{
				{"", "second-reply"},
				{"first", "first-reply"},
			} {
				err := store.Read(ctx, func(tx *ent.Tx) error {
					reply, err := channelReplyKey(ctx, tx, "binding", "clara", test.requested)
					if err != nil {
						return err
					}
					if reply != test.want {
						t.Errorf("reply to %q = %q, want %q", test.requested, reply, test.want)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
