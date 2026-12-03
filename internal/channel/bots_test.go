package channel

import (
	"bytes"
	"testing"
	"time"

	"clara/internal/db/ent/channelbinding"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	"clara/internal/testutil/postgresfixture"
)

func TestPrepareRetiresWeComRoutes(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testRetireWeCom(t, "") })
	t.Run("Postgres", func(t *testing.T) { testRetireWeCom(t, postgresfixture.DSN(t)) })
}

func testRetireWeCom(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	service, _ := pairingService(t, dsn, nil)
	database := service.database
	now := time.Now().UnixMilli()
	if err := database.ChannelBinding.Create().SetID("old-route").SetAccountID("one").SetPlatform(channelbinding.PlatformWecom).
		SetPeer("old-peer").SetBotID("old-bot").SetCursor("old-cursor").SetCredentialHash("old-hash").
		SetCredential([]byte("old-credential")).SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelBinding.Create().SetID("wechat-route").SetAccountID("one").SetPlatform(channelbinding.PlatformWechat).
		SetPeer("wechat-peer").SetCredentialHash("wechat-hash").SetCredential([]byte("wechat-credential")).SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelPairing.Create().SetID("old-code").SetAccountID("one").SetPlatform("wecom").SetBotID("old-bot").
		SetCodeHash("old-code-hash").SetExpiresAt(now + time.Hour.Milliseconds()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.Conversation.Create().SetID("chat").SetAccountID("one").
		SetKind(conversation.KindClara).SetTitle("Personal Agent").SetUpdatedAt(now).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	history, err := database.Message.Create().SetKey("historic").SetConversationID("chat").SetTurnID("turn").
		SetRole("channel").SetBody("historic message").SetCreatedAt(now).SetChannelID("old-route").
		SetChannelLabel("wecom · old-peer").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelInput.Create().SetBindingID("old-route").SetMessageID(history.ID).SetReplyKey("historic-reply").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	states := []string{"pending", "interrupted", "sending", "delivered"}
	for i, state := range states {
		if err := database.Message.Create().SetKey("message-" + state).SetConversationID("chat").SetTurnID("turn").
			SetRole("assistant").SetBody(state).SetCreatedAt(now).SetChannelID("old-route").SetDeliveryState(state).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := database.ChannelDelivery.Create().SetID(state).SetBindingID("old-route").SetTurnID("turn").SetSequence(int64(i + 1)).
			SetMessageID("message-" + state).SetState(state).SetCredential([]byte("old-credential")).SetBody(state).SetReplyKey("").Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := service.Prepare(ctx); err != nil {
			t.Fatal(err)
		}
	}
	pairing, err := database.ChannelPairing.Get(ctx, "old-code")
	if err != nil || pairing.ExpiresAt > time.Now().UnixMilli() {
		t.Fatalf("old pairing not expired: %v %v", pairing, err)
	}
	old, err := database.ChannelBinding.Get(ctx, "old-route")
	if err != nil || old.Enabled || old.BotID != "" || old.Cursor != "" || old.CredentialHash != "retired:old-route" {
		t.Fatalf("old route not retired: %v %v", old, err)
	}
	if bindings, err := service.List(ctx, "one"); err != nil || len(bindings) != 1 || bindings[0].ID != "wechat-route" || !bindings[0].Enabled {
		t.Fatalf("unexpected active routes: %v %v", bindings, err)
	}
	for _, previous := range states {
		delivery, err := database.ChannelDelivery.Get(ctx, previous)
		want := "canceled"
		if previous == "delivered" {
			want = previous
		}
		if err != nil || delivery.State != want || !bytes.Equal(delivery.Credential, old.Credential) {
			t.Fatalf("old %s delivery: %v %v", previous, delivery, err)
		}
		msg, err := database.Message.Query().Where(message.KeyEQ("message-" + previous)).Only(ctx)
		if err != nil || msg.DeliveryState != want {
			t.Fatalf("old %s message: %v %v", previous, msg, err)
		}
	}
	stored, err := database.Message.Get(ctx, history.ID)
	if err != nil || stored.Body != history.Body || stored.ChannelLabel != history.ChannelLabel || stored.ChannelID != history.ChannelID {
		t.Fatalf("history changed: %v %v", stored, err)
	}
	if input, err := database.ChannelInput.Query().Only(ctx); err != nil || input.MessageID != history.ID || input.ReplyKey != "historic-reply" {
		t.Fatalf("historic reply context changed: %v %v", input, err)
	}
}
