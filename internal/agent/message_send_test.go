package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/ent/channelinput"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/message"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/testutil"
	"clara-code/pkg/model"
)

func TestMessageSendToolReturnsChannelReceiptAfterCommit(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	resident, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const bindingID = "telegram-receipt-test"
	credential := []byte{1}
	if err := s.DB.ChannelBinding.Create().SetID(bindingID).SetAccountID("one").SetPlatform("telegram").
		SetPeer("10").SetCredential(credential).SetCredentialHash("receipt-test").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clara.SendChannel(ctx, "one", resident.ID, "Quote this message", "receipt-input", bindingID, "reply-key", credential, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, resident.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v, %v", state, err)
	}
	input, err := s.receive(ctx, j, state)
	if err != nil || len(input) != 1 {
		t.Fatalf("receive: %v, %v", len(input), err)
	}
	original, err := s.DB.Message.Query().Where(message.ConversationIDEQ(resident.ID), message.RoleEQ("channel")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.AwaitChannelDelivery = func(ctx context.Context, conversation, turn, id string) string {
		calls++
		row, err := s.DB.ChannelDelivery.Query().Where(channeldelivery.IDEQ(id), channeldelivery.TurnIDEQ(turn)).Only(ctx)
		if err != nil || conversation != resident.ID || row.State != "pending" || row.ReplyKey != "reply-key" {
			t.Fatalf("await before durable quote enqueue: row=%v conversation=%q err=%v", row, conversation, err)
		}
		return wire.DeliveryQuoteUnavailable
	}
	tool := s.Clara.sendTool(j, func() string { return "" })
	target := messageReference(original)
	invalid := `{"channel":"` + modelChannelReference(bindingID) + `","text":"visible","reply_to_message_id":"` + target + `"}`
	rejected, err := tool.Run(ctx, model.ToolCall{ID: "bad-param", Input: invalid})
	if err != nil || !rejected.IsError || calls != 0 {
		t.Fatalf("invalid quote argument accepted: %+v, %v", rejected, err)
	}
	raw, err := json.Marshal(SendOutput{Channel: modelChannelReference(bindingID), Text: "visible", ReplyTo: target})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Run(ctx, model.ToolCall{ID: "reply", Input: string(raw)})
	var receipt SentMessage
	if err != nil || result.IsError || json.Unmarshal([]byte(result.Content), &receipt) != nil ||
		calls != 1 || receipt.Status != wire.DeliveryQuoteUnavailable || !strings.HasPrefix(receipt.ID, "#") {
		t.Fatalf("unexpected quote receipt: %+v, %v", result, err)
	}
	if err := s.DB.Message.Update().Where(message.ConversationIDEQ(resident.ID), message.RoleEQ("assistant")).
		SetDeliveryState(wire.DeliveryQuoteUnavailable).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	state.Final = "A private follow-up"
	if err := s.Clara.checkReply(ctx, j, state); err != nil || state.ReplyReminderFor != original.ID {
		t.Fatalf("failed quote counted as a reply: reminder=%d, err=%v", state.ReplyReminderFor, err)
	}
	if err := s.DB.ChannelInput.Update().Where(channelinput.MessageIDEQ(original.ID)).SetReplyKey("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	unavailable, err := tool.Run(ctx, model.ToolCall{ID: "no-native-id", Input: string(raw)})
	if err != nil || !unavailable.IsError || calls != 1 {
		t.Fatalf("quote with no native ID was enqueued: %+v, %v", unavailable, err)
	}
	for _, test := range []struct {
		id       string
		replyArg string
	}{
		{id: "omitted-reply"},
		{id: "empty-reply", replyArg: `,"reply_to":""`},
	} {
		input := `{"channel":"` + modelChannelReference(bindingID) + `","text":"ordinary reply"` + test.replyArg + `}`
		result, err := tool.Run(ctx, model.ToolCall{ID: test.id, Input: input})
		var receipt SentMessage
		if err != nil || result.IsError || json.Unmarshal([]byte(result.Content), &receipt) != nil ||
			calls != 1 || receipt.Status != "pending" || !strings.HasPrefix(receipt.ID, "#") {
			t.Fatalf("%s unexpectedly waited for delivery: %+v, %v", test.id, result, err)
		}
	}
}

func TestWeChatDeliveryContextAndQuoteAreIndependent(t *testing.T) {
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
			binding, err := store.ChannelBinding.Create().SetID("binding").SetAccountID("owner").
				SetPlatform(channelbinding.PlatformWechat).SetPeer("peer").SetEnabled(true).
				SetCredentialHash("credential-hash").SetCredential([]byte{1}).Save(ctx)
			if err != nil {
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
				create := store.ChannelInput.Create().SetBindingID("binding").
					SetMessageID(row.ID).SetReplyKey(row.Key + "-context")
				if row.Key == "first" {
					create.SetMetadata(&wire.InboundMetadata{NativeMessageID: "9007199254740993"})
				}
				if err := create.Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			for _, test := range []struct{ requested, quote, wantError string }{
				{"", "", ""},
				{"first", "9007199254740993", ""},
				{"second", "", "This WeChat message has no native message ID for quoting"},
				{"missing", "", "Reply target is unavailable on this channel"},
			} {
				err := store.Read(ctx, func(tx *ent.Tx) error {
					key, options, err := channelDeliveryRoute(ctx, tx, binding, "clara", "", test.requested)
					if test.wantError != "" {
						if err == nil || err.Error() != test.wantError {
							t.Errorf("quote %q: got %v, want %q", test.requested, err, test.wantError)
						}
						return nil
					}
					if err != nil {
						return err
					}
					if key != "second-context" || options.QuoteMessageID != test.quote {
						t.Errorf("quote %q uses context %q and options %+v", test.requested, key, options)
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
