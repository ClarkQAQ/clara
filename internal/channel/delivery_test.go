package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/event"
	"clara-cloud/ent/message"
	"clara-cloud/ent/run"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil"
	"clara-cloud/internal/testutil/postgresfixture"
)

type deliveryAdapter struct {
	calls   []string
	failure error
}

func (a *deliveryAdapter) Send(_ context.Context, _ string, text string) error {
	a.calls = append(a.calls, text)
	return a.failure
}
func (a *deliveryAdapter) Receive(context.Context, string, wire.Receiver) (string, error) {
	return "", nil
}
func (a *deliveryAdapter) Close() error { return nil }

func TestMessageDeliveryOrderingRetryAndRouteInvalidation(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testMessageDelivery(t, "") })
	t.Run("Postgres", func(t *testing.T) { testMessageDelivery(t, postgresfixture.DSN(t)) })
}

func testMessageDelivery(t *testing.T, dsn string) {
	t.Helper()
	var logs bytes.Buffer
	previousLogger, previousWriter, previousFlags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(previousLogger)
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	})

	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}
	database, err := entstore.Initialize(ctx, entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	service, err := New(database, nil, nil, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	binding, err := service.Put(ctx, "one", "", "wechat", "123", "old-credential", true)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := service.enabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	binding = bindings[binding.ID]
	c, err := database.Conversation.Create().SetID("conversation").SetAccountID("one").SetTitle("Outbox").
		SetKind(conversation.KindClara).SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const runID = "outbox-run"
	if err := database.Run.Create().SetID(runID).SetConversationID(c.ID).SetKind(run.KindClara).
		SetSequence(1).SetState(run.StateRunning).SetStartedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	if delivery, _, err := service.claimDelivery(ctx, binding); err != nil || delivery != nil {
		t.Fatalf("claim empty outbox: %v %v", delivery, err)
	}
	if logs.Len() != 0 {
		t.Fatalf("empty outbox claim logged SQL: %s", &logs)
	}

	queue := func(binding Binding, sequence int64, key, text string) string {
		t.Helper()
		err := database.Write(ctx, func(tx *ent.Tx) error {
			if err := tx.Message.Create().SetKey(key).SetConversationID(c.ID).SetTurnID(runID).SetRole("assistant").
				SetBody(text).SetCreatedAt(1).SetChannelID(binding.ID).SetDeliveryState("pending").Exec(ctx); err != nil {
				return err
			}
			return tx.ChannelDelivery.Create().SetID(key).SetTurnID(runID).SetMessageID(key).SetBindingID(binding.ID).
				SetCredential(binding.Credential).SetBody(text).SetReplyKey("").SetSequence(sequence).Exec(ctx)
		})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	second := queue(binding, 20, "second", "two")
	first := queue(binding, 10, "first", "one")
	const firstFile = "first-file"
	if err := database.Message.Create().SetKey(firstFile).SetSendKey(first).SetConversationID(c.ID).SetTurnID(runID).
		SetRole("assistant").SetBody("").SetAttachment(json.RawMessage(`{"path":"/attached.png","name":"attached.png"}`)).
		SetCreatedAt(1).SetChannelID(binding.ID).SetDeliveryState("pending").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	assertState := func(id, want string) {
		t.Helper()
		stored, err := database.Message.Query().Where(message.KeyEQ(id)).Only(ctx)
		if err != nil || stored.DeliveryState != want {
			t.Fatalf("message %s = %v %v, want state %s", id, stored, err, want)
		}
	}
	type claimResult struct {
		row *ent.ChannelDelivery
		err error
	}
	claims := make(chan claimResult, 2)
	for range 2 {
		go func() {
			row, _, err := service.claimDelivery(ctx, binding)
			claims <- claimResult{row, err}
		}()
	}
	count := 0
	for range 2 {
		claim := <-claims
		if claim.err != nil {
			t.Fatal(claim.err)
		}
		if claim.row != nil {
			count++
			if claim.row.MessageID != first {
				t.Fatalf("claimed %s before the head", claim.row.MessageID)
			}
		}
	}
	if count != 1 {
		t.Fatalf("the head was claimed %d times", count)
	}
	assertState(first, "sending")
	assertState(firstFile, "sending")
	wake, unsubscribe := database.WatchTimeline(c.ID)
	defer unsubscribe()
	for range 2 {
		if err := service.recoverDeliveries(ctx); err != nil {
			t.Fatal(err)
		}
	}
	assertState(first, "interrupted")
	assertState(firstFile, "interrupted")
	count, err = database.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ("channel.interrupted")).Count(ctx)
	if err != nil || count != 1 {
		t.Fatalf("recovery events = %d %v", count, err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("recovery did not notify timeline watchers")
	}
	if err := service.Retry(ctx, "one", c.ID, runID, firstFile); err != nil {
		t.Fatal(err)
	}
	assertState(first, "pending")
	assertState(firstFile, "pending")
	adapter := &deliveryAdapter{failure: errors.New("acknowledgment lost")}
	if err := service.deliver(ctx, binding, adapter); err == nil {
		t.Fatal("unknown result not returned")
	}
	if err := service.deliver(ctx, binding, adapter); err != nil {
		t.Fatal(err)
	}
	if len(adapter.calls) != 1 {
		t.Fatal("later send overtook unknown first send")
	}
	assertState(first, "interrupted")
	if err := service.Retry(ctx, "one", c.ID, runID, second); !ent.IsNotFound(err) {
		t.Fatal("retried a message that was not interrupted")
	}
	if err := service.Retry(ctx, "two", c.ID, runID, first); !ent.IsNotFound(err) {
		t.Fatal("retried another account's message")
	}
	if err := service.Retry(ctx, "one", c.ID, runID, first); err != nil {
		t.Fatal(err)
	}
	adapter.failure = nil
	for range 2 {
		if err := service.deliver(ctx, binding, adapter); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(adapter.calls, ",") != "one,one,two" {
		t.Fatalf("order %v", adapter.calls)
	}
	assertState(firstFile, "delivered")
	third := queue(binding, 30, "third", "old target")
	if err := service.Delete(ctx, "two", binding.ID); err != nil {
		t.Fatal(err)
	}
	assertState(third, "pending")
	logs.Reset()
	claimed, owner, err := service.claimDelivery(ctx, binding)
	if err != nil || claimed == nil || claimed.MessageID != third {
		t.Fatalf("claim the old route: %v %v", claimed, err)
	}
	statements := strings.NewReplacer("`", "", `\"`, "").Replace(logs.String())
	if !strings.Contains(statements, "query=UPDATE channel_deliveries ") {
		t.Error("outbox claim did not log its state update")
	}
	fourth := queue(binding, 40, "fourth", "queued on old route")
	if _, err := service.Put(ctx, "one", binding.ID, "wechat", "456", "new-credential", true); err != nil {
		t.Fatal(err)
	}
	if state, err := service.saveDelivery(ctx, claimed, owner, "pending"); err != nil || state != "canceled" {
		t.Fatalf("finish the invalidated send: %q %v", state, err)
	}
	if err := service.deliver(ctx, binding, adapter); err != nil {
		t.Fatal(err)
	}
	if len(adapter.calls) != 3 {
		t.Fatal("stale binding delivered after route changed")
	}
	assertState(third, "canceled")
	assertState(fourth, "canceled")
	if err := service.Retry(ctx, "one", c.ID, runID, third); !ent.IsNotFound(err) {
		t.Fatal("canceled delivery retargeted")
	}
	current, err := service.enabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	newBinding := current[binding.ID]
	fifth := queue(newBinding, 50, "fifth", "new route")
	if err := service.deliver(ctx, newBinding, adapter); err != nil {
		t.Fatal(err)
	}
	assertState(fifth, "delivered")
}
