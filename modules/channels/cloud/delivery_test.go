package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/apperror"
	"clara/internal/config"
	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/postgresfixture"
)

type deliveryAdapter struct {
	calls   []string
	failure error
}

func (a *deliveryAdapter) Send(_ context.Context, _ wire.SendOptions, text string) error {
	a.calls = append(a.calls, text)
	return a.failure
}
func (a *deliveryAdapter) Receive(context.Context, string, wire.Receiver) (string, error) {
	return "", nil
}
func (a *deliveryAdapter) Close() error { return nil }

type gatedDeliveryAdapter struct {
	entered chan<- string
	release <-chan struct{}
}

type mediaDeliveryAdapter struct {
	deliveryAdapter
	prepared []string
	files    []wire.File
}

type attachmentDeliveryAdapter struct {
	sendText func(context.Context, string) error
	sendFile func(context.Context, wire.File) error
}

func (a attachmentDeliveryAdapter) Send(ctx context.Context, _ wire.SendOptions, text string) error {
	return a.sendText(ctx, text)
}

func (a attachmentDeliveryAdapter) SendFile(ctx context.Context, _ wire.SendOptions, file wire.File) error {
	return a.sendFile(ctx, file)
}

func (a *mediaDeliveryAdapter) PrepareFile(_ context.Context, f wire.File) (wire.File, error) {
	a.prepared = append(a.prepared, f.Name)
	if string(f.Body) == "invalid" || f.Type == wire.AttachmentSticker {
		return wire.File{}, wire.ErrAttachmentUnavailable
	}
	f.Body = append(f.Body, []byte(" prepared")...)
	f.Media = &wire.FileMedia{Width: 2, Height: 3}
	return f, nil
}

func (a *mediaDeliveryAdapter) SendFile(_ context.Context, _ wire.SendOptions, f wire.File) error {
	a.files = append(a.files, f)
	return nil
}

func (a gatedDeliveryAdapter) Send(ctx context.Context, _ wire.SendOptions, text string) error {
	select {
	case a.entered <- text:
	case <-ctx.Done():
		return ctx.Err()
	}
	switch text {
	case "gated reply":
		select {
		case <-a.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	case "missing quote":
		return wire.ErrQuoteUnavailable
	}
	return nil
}

func TestMessageDeliveryOrderingRetryAndRouteInvalidation(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testMessageDelivery(t, "") })
	t.Run("Postgres", func(t *testing.T) { testMessageDelivery(t, postgresfixture.DSN(t)) })
}

func TestWeChatOutboxPreservesAttachmentDeadline(t *testing.T) {
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs"}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	if err := testutil.Account(ctx, database, "one", "one@example.test"); err != nil {
		t.Fatal(err)
	}
	storage, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	values := runtimesettings.Defaults()
	values.Overrides.HTTPTimeout = 7 * time.Second
	settings, err := runtimesettings.OpenWithDefaults(ctx, database, values)
	if err != nil {
		t.Fatal(err)
	}
	storage.UseRuntimeSettings(settings)
	service := &Service{database: database, blobs: storage}
	binding := Binding{Platform: string(channelbinding.PlatformWechat), Account: "one"}
	if err := storage.Write(ctx, binding.Account, "/file", []byte("body"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		worker, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		var uploaded bool
		adapter := attachmentDeliveryAdapter{
			sendText: func(ctx context.Context, _ string) error {
				if d, ok := ctx.Deadline(); !ok || time.Until(d) != 2*time.Minute {
					t.Fatalf("text deadline = %v", d)
				}
				return nil
			},
			sendFile: func(ctx context.Context, _ wire.File) error {
				time.Sleep(91 * time.Second)
				uploaded = true
				return ctx.Err()
			},
		}
		err := service.sendOutput(worker, binding, adapter, "test", wire.SendOptions{}, "text", []byte(`[{"path":"/file","name":"file"}]`), 0)
		if err != nil || !uploaded {
			t.Fatalf("uploaded = %v, err = %v", uploaded, err)
		}
	})
}

func TestTelegramOutboxAttachmentDeadlinesAndRetry(t *testing.T) {
	ctx := t.Context()
	const largeFileSize = 32 << 20
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: largeFileSize}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	if err := testutil.Account(ctx, database, "one", "one@example.test"); err != nil {
		t.Fatal(err)
	}
	storage, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	service, err := New(database, storage, nil, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	const chat = "attachment-outbox"
	if err := database.Conversation.Create().SetID(chat).SetAccountID("one").SetTitle("Outbox").
		SetKind(conversation.KindClara).SetUpdatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	route, err := database.ChannelBinding.Create().SetID("telegram").SetAccountID("one").SetPlatform(channelbinding.PlatformTelegram).
		SetPeer("42").SetBotID("123").SetCredential([]byte("credential")).SetCredentialHash("credential").SetEnabled(true).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	binding := bindingValue(route)
	files := []outboundFile{
		{Path: "/one.bin", Name: "one.bin", SendType: wire.AttachmentFile},
		{Path: "/two.bin", Name: "two.bin", SendType: wire.AttachmentFile},
	}
	for _, file := range files {
		if err := storage.Write(ctx, binding.Account, file.Path, []byte(file.Name), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	queue := func(sequence int64, key string, files []outboundFile) {
		t.Helper()
		raw, err := json.Marshal(files)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.Message.Create().SetKey(key).SetConversationID(chat).SetTurnID("").SetRole("assistant").SetBody(key).
			SetCreatedAt(sequence).SetChannelID(binding.ID).SetDeliveryState("pending").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := database.ChannelDelivery.Create().SetID(key).SetMessageID(key).SetTurnID("").SetBindingID(binding.ID).
			SetCredential(binding.Credential).SetBody(key).SetReplyKey("").SetFiles(raw).SetSequence(sequence).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	assertState := func(key, state string, progress int64) {
		t.Helper()
		row, err := database.ChannelDelivery.Get(ctx, key)
		if err != nil || row.State != state || row.Progress != progress {
			t.Fatalf("delivery %s = %v, %v, want %s at progress %d", key, row, err, state, progress)
		}
		messageState, err := database.Message.Query().Where(message.KeyEQ(key)).Select(message.FieldDeliveryState).String(ctx)
		if err != nil || messageState != state {
			t.Fatalf("message %s = %s, %v, want %s", key, messageState, err, state)
		}
	}
	largeFiles := []outboundFile{
		{Path: "/sample.pdf", Name: "sample.pdf", SendType: wire.AttachmentFile},
		{Path: "/sample.zip", Name: "sample.zip", SendType: wire.AttachmentFile},
	}
	payload := make([]byte, largeFileSize)
	for _, file := range largeFiles {
		if err := storage.Write(ctx, binding.Account, file.Path, payload, 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	queue(1, "slow", largeFiles)
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		workerDeadline := started.Add(2 * time.Minute)
		worker, cancel := context.WithDeadline(t.Context(), workerDeadline)
		defer cancel()
		var calls []string
		adapter := attachmentDeliveryAdapter{
			sendText: func(ctx context.Context, body string) error {
				if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(workerDeadline) {
					t.Fatalf("text deadline = %v", deadline)
				}
				calls = append(calls, body)
				return nil
			},
			sendFile: func(ctx context.Context, file wire.File) error {
				if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(workerDeadline) {
					t.Fatalf("attachment deadline = %v", deadline)
				}
				if len(file.Body) != largeFileSize {
					t.Fatalf("attachment %s has %d bytes", file.Name, len(file.Body))
				}
				calls = append(calls, file.Name)
				time.Sleep(35 * time.Second)
				return ctx.Err()
			},
		}
		if advanced, err := service.deliver(worker, binding, adapter); !advanced || err != nil {
			t.Fatalf("deliver slow attachments: %v, %v", advanced, err)
		}
		if elapsed := time.Since(started); elapsed != 70*time.Second || !slices.Equal(calls, []string{"slow", "sample.pdf", "sample.zip"}) {
			t.Fatalf("slow delivery calls %v after %v", calls, elapsed)
		}
	})
	assertState("slow", "delivered", 3)

	queue(2, "rejected", files[:1])
	many := append(slices.Repeat(files[:1], 10), files[1])
	queue(3, "unknown", many)
	queue(4, "following", nil)
	var calls []string
	unknown := errors.New("attachment acknowledgment lost")
	failure := wire.ErrAttachmentUnavailable
	adapter := attachmentDeliveryAdapter{
		sendText: func(_ context.Context, body string) error {
			calls = append(calls, body)
			return nil
		},
		sendFile: func(_ context.Context, file wire.File) error {
			calls = append(calls, file.Name)
			if failure == wire.ErrAttachmentUnavailable || file.Name == "two.bin" {
				return failure
			}
			return nil
		},
	}
	if advanced, err := service.deliver(ctx, binding, adapter); !advanced || err != nil {
		t.Fatalf("settle rejected attachment: %v, %v", advanced, err)
	}
	assertState("rejected", wire.DeliveryAttachmentUnavailable, 1)
	failure = unknown
	if advanced, err := service.deliver(ctx, binding, adapter); advanced || !errors.Is(err, unknown) {
		t.Fatalf("settle unknown attachment: %v, %v", advanced, err)
	}
	assertState("unknown", "interrupted", 11)
	if advanced, err := service.deliver(ctx, binding, adapter); advanced || err != nil {
		t.Fatalf("later delivery overtook unknown attachment: %v, %v", advanced, err)
	}
	assertState("following", "pending", 0)
	if err := service.Retry(ctx, binding.Account, chat, "", "unknown"); err != nil {
		t.Fatal(err)
	}
	failure = nil
	for _, key := range []string{"unknown", "following"} {
		if advanced, err := service.deliver(ctx, binding, adapter); !advanced || err != nil {
			t.Fatalf("deliver %s after retry: %v, %v", key, advanced, err)
		}
	}
	assertState("unknown", "delivered", 12)
	assertState("following", "delivered", 1)
	want := append([]string{"rejected", "one.bin", "unknown"}, slices.Repeat([]string{"one.bin"}, 10)...)
	if !slices.Equal(calls, append(want, "two.bin", "two.bin", "following")) {
		t.Fatalf("attachment delivery and retry calls = %v", calls)
	}
}

func TestStandaloneChannelDeliveryRetriesAndDeletesWithConversation(t *testing.T) {
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	if err := testutil.Account(ctx, database, "one", "one@example.test"); err != nil {
		t.Fatal(err)
	}
	service, err := New(database, nil, nil, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	binding, err := service.Put(ctx, "one", "", "wechat", "123", "credential", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := service.enabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	binding = bindings[binding.ID]
	chat, err := database.Conversation.Create().SetID("personal").SetAccountID("one").SetTitle("Personal").
		SetKind(conversation.KindClara).SetUpdatedAt(1).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const key = "tick-message"
	if err := database.Message.Create().SetKey(key).SetConversationID(chat.ID).SetTurnID("").SetRole("assistant").
		SetBody("Tick finding").SetCreatedAt(1).SetChannelID(binding.ID).SetDeliveryState("pending").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelDelivery.Create().SetID(key).SetTurnID("").SetMessageID(key).SetBindingID(binding.ID).
		SetCredential(binding.Credential).SetBody("Tick finding").SetReplyKey("").SetSequence(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("unknown outcome")
	adapter := &deliveryAdapter{failure: failed}
	if _, err := service.deliver(ctx, binding, adapter); !errors.Is(err, failed) {
		t.Fatalf("deliver interrupted Tick notification: %v", err)
	}
	if err := service.Retry(ctx, "one", chat.ID, ""); !ent.IsNotFound(err) {
		t.Fatalf("retry must identify the standalone message: %v", err)
	}
	if err := service.Retry(ctx, "one", chat.ID, "", key); err != nil {
		t.Fatal(err)
	}
	adapter.failure = nil
	if delivered, err := service.deliver(ctx, binding, adapter); err != nil || !delivered || len(adapter.calls) != 2 {
		t.Fatalf("retry Tick notification: %v %v %v", delivered, err, adapter.calls)
	}
	state, err := database.Message.Query().Where(message.KeyEQ(key)).Select(message.FieldDeliveryState).String(ctx)
	if err != nil || state != "delivered" {
		t.Fatalf("notification delivery state: %q %v", state, err)
	}
	if err := database.Write(ctx, func(tx *ent.Tx) error { return store.DeleteConversationDeliveries(ctx, tx, chat.ID) }); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ChannelDelivery.Get(ctx, key); !ent.IsNotFound(err) {
		t.Fatalf("standalone outbox row remains after cleanup: %v", err)
	}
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
	database, err := store.Initialize(ctx, store.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	billingfixture.Enable(t, database, 0)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	service, err := New(database, nil, nil, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	binding, err := service.Put(ctx, "one", "", "wechat", "123", "old-credential", true, nil)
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
	if delivery, _, _, err := service.claimDelivery(ctx, binding); err != nil || delivery != nil {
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
			row, _, _, err := service.claimDelivery(ctx, binding)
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
	retryWake, unwatchOutbox := database.WatchChannelOutbox(binding.ID)
	defer unwatchOutbox()
	if err := service.Retry(ctx, "one", c.ID, runID, firstFile); err != nil {
		t.Fatal(err)
	}
	select {
	case <-retryWake:
	default:
		t.Fatal("retry did not wake the channel outbox")
	}
	assertState(first, "pending")
	assertState(firstFile, "pending")
	adapter := &deliveryAdapter{failure: errors.New("acknowledgment lost")}
	if advanced, err := service.deliver(ctx, binding, adapter); err == nil || advanced {
		t.Fatal("unknown result not returned")
	}
	if advanced, err := service.deliver(ctx, binding, adapter); err != nil || advanced {
		t.Fatal(err)
	}
	if len(adapter.calls) != 1 {
		t.Fatal("later send overtook unknown first send")
	}
	assertState(first, "interrupted")
	for _, confirm := range []bool{true, false} {
		if err := service.ResolveDelivery(ctx, "one", c.ID, runID, first, first, 1, confirm); !ent.IsNotFound(err) {
			t.Fatalf("accepted a stale interruption: %v", err)
		}
	}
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
		if advanced, err := service.deliver(ctx, binding, adapter); err != nil || !advanced {
			t.Fatalf("delivery did not advance: %v", err)
		}
	}
	if strings.Join(adapter.calls, ",") != "one,one,two" {
		t.Fatalf("order %v", adapter.calls)
	}
	assertState(firstFile, "delivered")
	unknown := queue(binding, 21, "uncertain", "batch")
	head, ownerID, _, err := service.claimDelivery(ctx, binding)
	if err != nil || head == nil {
		t.Fatalf("claim: %v", err)
	}
	if err := service.markDeliveryProgress(ctx, unknown, 1, json.RawMessage(`[{"name":"result.csv"}]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := service.saveDelivery(ctx, head, ownerID, "interrupted"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Put(ctx, "one", binding.ID, "", "", "", false, nil); err != nil {
		t.Fatal(err)
	}
	retryErr := service.ResolveDelivery(ctx, "one", c.ID, runID, unknown, unknown, 1, false)
	if detail, ok := apperror.Details(retryErr); !ok || detail.Reason != "delivery_channel_disabled" {
		t.Fatalf("retry on paused channel: %v", retryErr)
	}
	if err := service.ResolveDelivery(ctx, "one", c.ID, runID, unknown, unknown, 1, true); err != nil {
		t.Fatal(err)
	}
	assertState(unknown, "confirmed")
	if _, err := service.Put(ctx, "one", binding.ID, "", "", "", true, nil); err != nil {
		t.Fatal(err)
	}
	if row, err := database.ChannelDelivery.Get(ctx, unknown); err != nil || row.Progress != 1 || row.State != "confirmed" {
		t.Fatalf("manual confirmation changed delivery evidence: %v %v", row, err)
	}
	if err := service.ResolveDelivery(ctx, "one", c.ID, runID, unknown, unknown, 1, false); !ent.IsNotFound(err) {
		t.Fatalf("retried confirmed batch: %v", err)
	}
	racing := queue(binding, 22, "race", "confirm or retry")
	head, ownerID, _, err = service.claimDelivery(ctx, binding)
	if err != nil || head == nil || head.ID != racing {
		t.Fatalf("confirmation did not release the queue: %v %v", head, err)
	}
	if _, err := service.saveDelivery(ctx, head, ownerID, "interrupted"); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, confirm := range []bool{true, false} {
		go func() { results <- service.ResolveDelivery(ctx, "one", c.ID, runID, racing, racing, 1, confirm) }()
	}
	winners := 0
	for range 2 {
		if err := <-results; err == nil {
			winners++
		} else if !ent.IsNotFound(err) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent actions succeeded %d times", winners)
	}
	if row, err := database.ChannelDelivery.Get(ctx, racing); err != nil {
		t.Fatal(err)
	} else if row.State == "pending" {
		// Settle the winning retry without invoking an external adapter.
		retryHead, owner, _, err := service.claimDelivery(ctx, binding)
		if err != nil || retryHead == nil || retryHead.ID != racing {
			t.Fatalf("retry head: %v %v", retryHead, err)
		}
		if _, err := service.saveDelivery(ctx, retryHead, owner, "delivered"); err != nil {
			t.Fatal(err)
		}
	} else if row.State != "confirmed" {
		t.Fatalf("unexpected state %s", row.State)
	}
	third := queue(binding, 30, "third", "old target")
	if err := service.Delete(ctx, "two", binding.ID); err != nil {
		t.Fatal(err)
	}
	assertState(third, "pending")
	logs.Reset()
	claimed, owner, _, err := service.claimDelivery(ctx, binding)
	if err != nil || claimed == nil || claimed.MessageID != third {
		t.Fatalf("claim the old route: %v %v", claimed, err)
	}
	statements := strings.NewReplacer("`", "", `\"`, "").Replace(logs.String())
	if !strings.Contains(statements, "query=UPDATE channel_deliveries ") {
		t.Error("outbox claim did not log its state update")
	}
	fourth := queue(binding, 40, "fourth", "queued on old route")
	routeChanges, stopWatching := database.WatchTimeline(c.ID)
	defer stopWatching()
	if _, err := service.Put(ctx, "one", binding.ID, "wechat", "456", "new-credential", true, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-routeChanges:
	default:
		t.Fatal("route replacement did not refresh the canceled message")
	}
	if !database.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ("message"), event.BodyEQ(fourth)).ExistX(ctx) {
		t.Fatal("missing cancellation event for paged message")
	}
	if state, err := service.saveDelivery(ctx, claimed, owner, "pending"); err != nil || state != "canceled" {
		t.Fatalf("finish the invalidated send: %q %v", state, err)
	}
	if advanced, err := service.deliver(ctx, binding, adapter); err != nil || advanced {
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
	if advanced, err := service.deliver(ctx, newBinding, adapter); err != nil || !advanced {
		t.Fatalf("new route delivery did not advance: %v", err)
	}
	assertState(fifth, "delivered")
	unavailable := queue(newBinding, 55, "unavailable", "offline reply")
	adapter.failure = wire.ErrUnavailable
	if advanced, err := service.deliver(ctx, newBinding, adapter); !errors.Is(err, wire.ErrUnavailable) || advanced {
		t.Fatalf("an unavailable route should wait before retrying: %v", err)
	}
	assertState(unavailable, "pending")
	adapter.failure = nil
	if advanced, err := service.deliver(ctx, newBinding, adapter); err != nil || !advanced {
		t.Fatalf("reconnected route did not advance: %v", err)
	}
	assertState(unavailable, "delivered")

	input, err := database.Message.Create().SetKey("incoming-channel").SetConversationID(c.ID).SetTurnID(runID).
		SetRole("channel").SetBody("question").SetCreatedAt(2).SetChannelID(newBinding.ID).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelInput.Create().SetMessageID(input.ID).SetBindingID(newBinding.ID).SetReplyKey("context").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	turnInput, err := database.TurnInput.Create().SetMessageID(input.ID).SetTurnID(runID).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertPendingWithoutWait := func(delivery string) {
		t.Helper()
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if status := service.AwaitDelivery(short, c.ID, runID, delivery); status != "pending" || short.Err() != nil {
			t.Fatalf("immediate receipt for %s = %q (context error %v)", delivery, status, short.Err())
		}
	}
	blocked := queue(newBinding, 60, "older-interrupted", "earlier reply")
	reply := queue(newBinding, 70, "same-turn", "gated reply")
	if status := service.AwaitDelivery(ctx, "other-conversation", runID, reply); status != "" {
		t.Fatalf("another conversation obtained a receipt: %q", status)
	}
	assertPendingWithoutWait(reply)
	if err := database.TurnInput.UpdateOneID(turnInput.ID).SetDelivered(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelDelivery.UpdateOneID(blocked).SetState("interrupted").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	assertPendingWithoutWait(reply)
	receipt, stopReceipt := database.WatchDelivery(blocked)
	outbox, stopOutbox := database.WatchChannelOutbox(newBinding.ID)
	if err := database.ChannelDelivery.DeleteOneID(blocked).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, wake := range []<-chan struct{}{receipt, outbox} {
		select {
		case <-wake:
		default:
			t.Fatal("head removal did not wake receipt and outbox")
		}
	}
	stopReceipt()
	stopOutbox()
	entered, release := make(chan string, 3), make(chan struct{})
	lifetime, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		service.outbox(lifetime, newBinding, gatedDeliveryAdapter{entered: entered, release: release}, time.Hour)
	}()
	defer func() {
		stopWorker()
		<-workerDone
	}()
	nextSend := func(want string) {
		t.Helper()
		select {
		case got := <-entered:
			if want != got {
				t.Fatalf("sent %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("outbox did not send %q", want)
		}
	}
	nextSend("gated reply")
	assertState(reply, "sending")
	short, stopWaiting := context.WithTimeout(ctx, 125*time.Millisecond)
	if status := service.AwaitDelivery(short, c.ID, runID, reply); status != "sending" || short.Err() != context.DeadlineExceeded {
		stopWaiting()
		t.Fatalf("aborted wait settled the delivery: %q, %v", status, short.Err())
	}
	stopWaiting()
	t.Run("receipt timeout leaves delivery in flight", func(t *testing.T) {
		cfg := cfg
		cfg.BlobBackend = "localfs"
		storage, err := blob.New(ctx, database, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer storage.Close()
		values := runtimesettings.Defaults()
		values.Overrides.ChannelReceiptTimeout = 125 * time.Millisecond
		settings, err := runtimesettings.OpenWithDefaults(ctx, database, values)
		if err != nil {
			t.Fatal(err)
		}
		storage.UseRuntimeSettings(settings)
		observer := &Service{database: database, blobs: storage}
		wait, cancelWait := context.WithTimeout(ctx, 2*time.Second)
		defer cancelWait()
		if status := observer.AwaitDelivery(wait, c.ID, runID, reply); status != "sending" || wait.Err() != nil {
			t.Fatalf("receipt wait = %q, caller = %v", status, wait.Err())
		}
	})
	assertState(reply, "sending")
	settled := make(chan string, 1)
	go func() { settled <- service.AwaitDelivery(ctx, c.ID, runID, reply) }()
	select {
	case status := <-settled:
		t.Fatalf("reply returned before its delivery settled: %q", status)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case status := <-settled:
		if status != "delivered" {
			t.Fatalf("same-turn reply receipt = %q", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reply did not settle")
	}
	invalidQuote := queue(newBinding, 80, "invalid-quote", "missing quote")
	nextSend("missing quote")
	if state := service.AwaitDelivery(ctx, c.ID, runID, invalidQuote); state != wire.DeliveryQuoteUnavailable {
		t.Fatalf("invalid quote receipt = %q", state)
	}
	assertState(invalidQuote, wire.DeliveryQuoteUnavailable)
	corrected := queue(newBinding, 90, "corrected", "corrected reply")
	nextSend("corrected reply")
	if state := service.AwaitDelivery(ctx, c.ID, runID, corrected); state != "delivered" {
		t.Fatalf("corrected reply receipt = %q", state)
	}
	if count, err := database.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(newBinding.ID),
		channeldelivery.StateEQ("interrupted")).Count(ctx); err != nil || count != 0 {
		t.Fatalf("terminal quote rejection blocked the outbox: %d, %v", count, err)
	}
	stopWorker()
	<-workerDone
	cfg.BlobBackend, cfg.MaxFileBytes = "localfs", 1<<20
	storage, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	service.blobs = storage
	files := []outboundFile{
		{Path: "/valid.png", Name: "valid.png", SendType: wire.AttachmentImage},
		{Path: "/invalid.png", Name: "invalid.png", SendType: wire.AttachmentImage},
		{Path: "/legacy.png", Name: "legacy.png", Mime: "image/png"},
	}
	for index, body := range []string{"valid", "invalid", "legacy"} {
		if err := storage.Write(ctx, newBinding.Account, files[index].Path, []byte(body), 0600, false, false); err != nil {
			t.Fatal(err)
		}
	}
	queueFiles := func(sequence int64, id, text string, files []outboundFile, progress int64) string {
		t.Helper()
		id = queue(newBinding, sequence, id, text)
		raw, err := json.Marshal(files)
		if err != nil {
			t.Fatal(err)
		}
		if err := database.ChannelDelivery.UpdateOneID(id).SetFiles(raw).SetProgress(progress).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		return id
	}
	invalidMedia := queueFiles(100, "invalid-media", "must not send before checking all media", files[:2], 0)
	resumedMedia := queueFiles(110, "resumed-media", "already sent", []outboundFile{files[1], files[0], files[2]}, 2)
	media := &mediaDeliveryAdapter{}
	if advanced, err := service.deliver(ctx, newBinding, media); err != nil || !advanced {
		t.Fatalf("invalid media did not settle: %v", err)
	}
	assertState(invalidMedia, wire.DeliveryAttachmentUnavailable)
	if len(media.calls) != 0 || len(media.files) != 0 || strings.Join(media.prepared, ",") != "valid.png,invalid.png" {
		t.Fatalf("sending started before preflight finished: %+v", media)
	}
	media.prepared = nil
	if advanced, err := service.deliver(ctx, newBinding, media); err != nil || !advanced {
		t.Fatalf("later media could not resume after terminal rejection: %v", err)
	}
	assertState(resumedMedia, "delivered")
	if len(media.calls) != 0 || len(media.files) != 2 || strings.Join(media.prepared, ",") != "valid.png" ||
		media.files[0].Type != wire.AttachmentImage || media.files[0].Media == nil || string(media.files[0].Body) != "valid prepared" ||
		media.files[1].Type != "" || media.files[1].Mime != "image/png" || string(media.files[1].Body) != "legacy" {
		t.Fatalf("resumed media changed order, bytes, or types: %+v", media)
	}

	const animated = "GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff" + "\x2c\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02\x44\x01\x00" + "\x2c\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02\x4c\x01\x00\x3b"
	if err := storage.Write(ctx, newBinding.Account, "/reaction.gif", []byte(animated), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	media.files = nil
	gif := queueFiles(120, "sticker-gif", "", []outboundFile{{Path: "/reaction.gif", Name: "reaction.gif", SendType: wire.AttachmentSticker}}, 0)
	if advanced, err := service.deliver(ctx, newBinding, media); err != nil || !advanced {
		t.Fatalf("animation fallback: %v", err)
	}
	assertState(gif, "delivered")
	if len(media.files) != 1 || media.files[0].Type != wire.AttachmentFile || string(media.files[0].Body) != animated {
		t.Fatalf("animation lost: %+v", media.files)
	}
	actual, err := database.ChannelDelivery.Get(ctx, gif)
	var delivered []outboundFile
	if err != nil || json.Unmarshal(actual.Files, &delivered) != nil || len(delivered) != 1 || delivered[0].SendType != wire.AttachmentFile {
		t.Fatalf("delivery format: %+v, %v", delivered, err)
	}
}

func TestWeChatEncryptedLargePDF(t *testing.T) {
	ctx := t.Context()
	service, cfg := pairingService(t, "", nil)
	cfg.BlobBackend = "localfs"
	storage, err := blob.New(ctx, service.database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	values := runtimesettings.Defaults()
	values.Storage.MaxFileBytes = 16 << 20
	values.Overrides.PDFBytes = 64 << 20
	settings, err := runtimesettings.OpenWithDefaults(ctx, service.database, values)
	if err != nil {
		t.Fatal(err)
	}
	storage.UseRuntimeSettings(settings)
	service.blobs = storage

	const size = 40 << 20
	pdf := make([]byte, size, size+16)
	copy(pdf, "%PDF-1.7\n")
	copy(pdf[size-6:], "%%EOF\n")
	var mu sync.Mutex
	var encrypted []byte
	var posted struct {
		Msg struct {
			Items json.RawMessage `json:"item_list"`
		}
	}
	var uploads, sends, downloads int
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/ilink/bot/getuploadurl":
			io.WriteString(w, `{"upload_param":"fixture"}`)
		case "/upload":
			uploads++
			encrypted = make([]byte, size+16)
			if _, err := io.ReadFull(r.Body, encrypted); err != nil || r.ContentLength != int64(len(encrypted)) || bytes.Equal(encrypted[:size], pdf) {
				t.Errorf("invalid encrypted PDF: %d bytes, %v", r.ContentLength, err)
			}
		case "/ilink/bot/sendmessage":
			sends++
			if err := json.NewDecoder(r.Body).Decode(&posted); err != nil {
				t.Error(err)
			}
			io.WriteString(w, "{}")
		case "/ilink/bot/getupdates":
			fmt.Fprintf(w, `{"get_updates_buf":"next","msgs":[{"message_id":"7","from_user_id":"peer","message_type":1,"context_token":"context","item_list":%s}]}`, posted.Msg.Items)
		case "/download":
			downloads++
			_, _ = w.Write(encrypted)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	service.config.WeChatAPIBase, service.config.WeChatCDNBase = fixture.URL, fixture.URL
	route, err := service.Put(ctx, "one", "", "wechat", "peer", "token", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	routes, err := service.enabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	binding := routes[route.ID]
	adapter, err := service.adapter(binding)
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.Close()
	file := wire.File{Name: "report.pdf", Type: wire.AttachmentFile, Mime: "application/pdf", Body: pdf}
	if err := adapter.(wire.FileSender).SendFile(ctx, wire.SendOptions{ContextToken: "context"}, file); err != nil {
		t.Fatal(err)
	}
	var path string
	cursor, err := adapter.Receive(ctx, "start", func(in wire.Inbound) error {
		if len(in.Files) != 1 || in.Files[0].Name != file.Name || !bytes.Equal(in.Files[0].Body, pdf) {
			return errors.New("decrypted WeChat PDF differs from the original")
		}
		refs, err := service.storeInboundFiles(ctx, binding, [32]byte{}, in.Files, false, &in.Text)
		if err != nil {
			return err
		}
		if len(refs) != 1 {
			return fmt.Errorf("PDF was not stored: %s", in.Text)
		}
		path = refs[0].Path
		return nil
	})
	if err != nil || cursor != "next" || path == "" {
		t.Fatalf("receiving PDF: cursor=%q, path=%q, err=%v", cursor, path, err)
	}
	content, err := storage.ChatFileContent(ctx, binding.Account, path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := storage.ReadDownload(ctx, content)
	if err != nil || !bytes.Equal(got, pdf) {
		t.Fatalf("stored PDF differs after %d bytes: %v", len(got), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if uploads != 1 || sends != 1 || downloads != 1 {
		t.Fatalf("uploads=%d, sends=%d, downloads=%d", uploads, sends, downloads)
	}
}
