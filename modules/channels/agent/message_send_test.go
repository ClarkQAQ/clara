package messaging_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/channelinput"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/agent"
	"clara/internal/selected/channels/cloud/wire"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/testutil"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestMessageSendTypedAttachmentsAndLegacyReplay(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const telegram, wechat = "media-telegram", "media-wechat"
	for id, platform := range map[string]channelbinding.Platform{telegram: channelbinding.PlatformTelegram, wechat: channelbinding.PlatformWechat} {
		if err := s.DB.ChannelBinding.Create().SetID(id).SetAccountID("one").SetPlatform(platform).SetPeer(id).
			SetCredential([]byte(id)).SetCredentialHash(id).SetEnabled(true).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Blobs.Write(ctx, "one", "/attachment.dat", []byte("fixture"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, resident.ID, "send an attachment", "steer")
	j := agenttest.NextJob(t, s, resident.ID)
	if state, err := s.Execution.Begin(ctx, j); err != nil || state == nil {
		t.Fatalf("begin: %v, %v", state, err)
	}
	channels, err := s.Messages.ChannelsTool("one").Run(ctx, model.ToolCall{Input: "{}"})
	var discovered []struct {
		Channel         string                `json:"channel"`
		AttachmentTypes []wire.AttachmentType `json:"attachment_types"`
	}
	if err != nil || channels.IsError || json.Unmarshal([]byte(channels.Content), &discovered) != nil || len(discovered) != 3 {
		t.Fatalf("discovery = %+v, %v", channels, err)
	}
	want := map[string][]wire.AttachmentType{
		"web":                                   {wire.AttachmentFile, wire.AttachmentSticker},
		chatlog.ModelChannelReference(wechat):   {wire.AttachmentFile, wire.AttachmentImage, wire.AttachmentSticker},
		chatlog.ModelChannelReference(telegram): {wire.AttachmentFile, wire.AttachmentImage, wire.AttachmentSticker, wire.AttachmentVoice, wire.AttachmentAudio, wire.AttachmentVideo},
	}
	for _, channel := range discovered {
		if !slices.Equal(channel.AttachmentTypes, want[channel.Channel]) {
			t.Fatalf("channel %q advertised %+v", channel.Channel, channel.AttachmentTypes)
		}
	}
	sender := s.Messages.SendTool(j, func() string { return "/mnt" })
	send := func(id, input string) tool.Result {
		t.Helper()
		result, err := sender.Run(ctx, model.ToolCall{ID: id, Input: input})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	readReceipt := func(result tool.Result) chatlog.SentMessage {
		t.Helper()
		var receipt chatlog.SentMessage
		if result.IsError || json.Unmarshal([]byte(result.Content), &receipt) != nil || !strings.HasPrefix(receipt.ID, "#") {
			t.Fatalf("invalid send receipt: %+v", result)
		}
		return receipt
	}
	base := `{"channel":"` + chatlog.ModelChannelReference(telegram) + `","attachments":[`
	const file = "local:///mnt/attachment.dat"
	const image = `{"path":"` + file + `","type":"image"}`
	const document = `{"path":"` + file + `","type":"file"}`
	for _, invalid := range []string{
		`{"channel":"web","attachments":[{"path":"local:///mnt/attachment.dat","type":"sticker"}]}`,
		base + `{"path":"` + file + `","type":"sticker"}]}`,
		`{"channel":"web","attachments":[{"path":"local:///mnt/missing","type":"video"}]}`,
		`{"channel":"` + chatlog.ModelChannelReference(wechat) + `","attachments":[{"path":"` + file + `","type":"voice"}]}`,
		base + `{"path":"` + file + `"}]}`,
		base + `{"path":"` + file + `","type":"image","extra":true}]}`,
		base + `{"path":"` + file + `","type":"invalid"}]}`,
	} {
		if result := send("invalid", invalid); !result.IsError {
			t.Fatalf("invalid attachment accepted: %s", invalid)
		}
	}
	agenttest.CountTest(t, 0, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(j.Turn)))
	agenttest.CountTest(t, 0, s.DB.Message.Query().Where(message.TurnIDEQ(j.Turn), message.RoleEQ("assistant")))
	many := base + strings.Repeat(document+",", 10) + document + "]}"
	readReceipt(send("eleven", many))
	readReceipt(send("eleven", many))
	agenttest.CountTest(t, 1, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(j.Turn)))
	agenttest.CountTest(t, 11, s.DB.Message.Query().Where(message.TurnIDEQ(j.Turn), message.RoleEQ("assistant")))
	awaited := 0
	s.AwaitChannelDelivery = func(ctx context.Context, conversationID, turn, key string) string {
		awaited++
		delivery, err := s.DB.ChannelDelivery.Query().Where(channeldelivery.IDEQ(key), channeldelivery.TurnIDEQ(turn)).Only(ctx)
		var files []chatlog.MessageAttachment
		if err != nil || conversationID != resident.ID || json.Unmarshal(delivery.Files, &files) != nil || len(files) != 1 || files[0].SendType != wire.AttachmentImage {
			t.Fatalf("native attachment was not committed before await: %+v, %v", delivery, err)
		}
		return wire.DeliveryAttachmentUnavailable
	}
	if receipt := readReceipt(send("native", base+image+` ]}`)); receipt.Status != wire.DeliveryAttachmentUnavailable || awaited != 1 {
		t.Fatalf("native receipt=%+v, waits=%d", receipt, awaited)
	}
	if result := send("native", base+document+` ]}`); !result.IsError || awaited != 1 {
		t.Fatalf("same path with changed type was accepted: %+v", result)
	}
	legacy := base + `"` + file + `"]}`
	if receipt := readReceipt(send("legacy", legacy)); receipt.Status != "pending" || readReceipt(send("legacy", legacy)) != receipt || awaited != 1 {
		t.Fatalf("legacy attachment did not replay: %+v, waits=%d", receipt, awaited)
	}
	key := chatlog.OutputMessageKey(j.Turn, "legacy")
	delivery, err := s.DB.ChannelDelivery.Get(ctx, key)
	if err != nil || strings.Contains(string(delivery.Files), "send_type") {
		t.Fatalf("legacy record changed format: %+v, %v", delivery, err)
	}
	agenttest.CountTest(t, 3, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(j.Turn)))
}

func TestMessageSendToolReturnsChannelReceiptAfterCommit(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	const bindingID = "telegram-receipt-test"
	credential := []byte{1}
	if err := s.DB.ChannelBinding.Create().SetID(bindingID).SetAccountID("one").SetPlatform("telegram").
		SetPeer("10").SetCredential(credential).SetCredentialHash("receipt-test").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.SendChannel(ctx, "one", resident.ID, "Quote this message", "receipt-input", bindingID, "reply-key", credential, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, resident.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin: %v, %v", state, err)
	}
	input, err := s.Execution.Receive(ctx, j, state)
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
	tool := s.Messages.SendTool(j, func() string { return "" })
	target := chatlog.MessageReference(original)
	invalid := `{"channel":"` + chatlog.ModelChannelReference(bindingID) + `","text":"visible","reply_to_message_id":"` + target + `"}`
	rejected, err := tool.Run(ctx, model.ToolCall{ID: "bad-param", Input: invalid})
	if err != nil || !rejected.IsError || calls != 0 {
		t.Fatalf("invalid quote argument accepted: %+v, %v", rejected, err)
	}
	raw, err := json.Marshal(chatlog.SendOutput{Channel: chatlog.ModelChannelReference(bindingID), Text: "visible", ReplyTo: target})
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Run(ctx, model.ToolCall{ID: "reply", Input: string(raw)})
	var receipt chatlog.SentMessage
	if err != nil || result.IsError || json.Unmarshal([]byte(result.Content), &receipt) != nil ||
		calls != 1 || receipt.Status != wire.DeliveryQuoteUnavailable || !strings.HasPrefix(receipt.ID, "#") {
		t.Fatalf("unexpected quote receipt: %+v, %v", result, err)
	}
	if err := s.DB.Message.Update().Where(message.ConversationIDEQ(resident.ID), message.RoleEQ("assistant")).
		SetDeliveryState(wire.DeliveryQuoteUnavailable).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	state.Final = "A private follow-up"
	if err := s.Execution.CheckReply(ctx, j, state); err != nil || state.ReplyReminderFor != original.ID {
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
		input := `{"channel":"` + chatlog.ModelChannelReference(bindingID) + `","text":"ordinary reply"` + test.replyArg + `}`
		result, err := tool.Run(ctx, model.ToolCall{ID: test.id, Input: input})
		var receipt chatlog.SentMessage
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
			store := agenttest.OpenAgentFeatureTestStore(t, backend)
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
					key, options, err := messaging.ChannelDeliveryRoute(ctx, tx, binding, "clara", "", test.requested)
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
