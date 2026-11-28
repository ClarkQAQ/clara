package channel

import (
	"context"
	"encoding/base64"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/run"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil"
)

const typingTestTurn = "typing-turn"
const legacyTypingInput = -1

func newTypingTestService(t *testing.T) *Service {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		TelegramBotToken: "123:" + strings.Repeat("a", 25), TelegramAPIID: 1, TelegramAPIHash: "test-api-hash"}
	database, err := entstore.Initialize(ctx, entstore.Config{DataRoot: cfg.DataRoot})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	for _, owner := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, owner, owner+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.Conversation.Create().SetID("typing-chat").SetAccountID("one").SetTitle("Typing").
		SetKind(conversation.KindClara).SetUpdatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.Run.Create().SetID(typingTestTurn).SetConversationID("typing-chat").SetKind(run.KindClara).
		SetSequence(1).SetState(run.StateRunning).SetStartedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	service, err := New(database, nil, nil, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func createTypingTestBinding(t *testing.T, service *Service, id, owner, peer, bot string, platform channelbinding.Platform, enabled bool) {
	t.Helper()
	if err := service.database.ChannelBinding.Create().SetID(id).SetAccountID(owner).SetPlatform(platform).SetPeer(peer).
		SetBotID(bot).SetCredential([]byte(id)).SetCredentialHash(id).SetEnabled(enabled).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func createTypingTestInput(t *testing.T, service *Service, index, topic int, binding, token string, delivered bool) {
	t.Helper()
	ctx := t.Context()
	msg, err := service.database.Message.Create().SetKey("typing-input-" + strconv.Itoa(index)).SetConversationID("typing-chat").
		SetTurnID(typingTestTurn).SetRole("channel").SetBody("test input").SetChannelID(binding).SetCreatedAt(int64(index)).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if token != "" {
		sealed, err = service.seal(binding, token)
		if err != nil {
			t.Fatal(err)
		}
	}
	input := service.database.ChannelInput.Create().SetMessageID(msg.ID).SetBindingID(binding).
		SetReplyKey(base64.RawStdEncoding.EncodeToString(sealed))
	if topic != legacyTypingInput {
		input.SetMetadata(&wire.InboundMetadata{NativeMessageID: strconv.Itoa(index), TopicID: topic})
	}
	if err := input.Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.database.TurnInput.Create().SetTurnID(typingTestTurn).SetMessageID(msg.ID).SetDelivered(delivered).Exec(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestChannelTypingFindsOnlyConsumedAndAvailableDestinations(t *testing.T) {
	service := newTypingTestService(t)
	createTypingTestBinding(t, service, "telegram", "one", "42", "123", channelbinding.PlatformTelegram, true)
	createTypingTestBinding(t, service, "legacy", "one", "43", "123", channelbinding.PlatformTelegram, true)
	createTypingTestBinding(t, service, "old-bot", "one", "42", "321", channelbinding.PlatformTelegram, true)
	createTypingTestBinding(t, service, "wechat", "one", "wechat-peer", "", channelbinding.PlatformWechat, true)
	createTypingTestBinding(t, service, "paused", "one", "paused-peer", "", channelbinding.PlatformWechat, false)
	createTypingTestBinding(t, service, "other-account", "two", "other-peer", "", channelbinding.PlatformWechat, true)
	createTypingTestInput(t, service, 1, 0, "telegram", "", true)
	createTypingTestInput(t, service, 2, 7, "telegram", "", true)
	createTypingTestInput(t, service, 3, 7, "telegram", "", true)
	createTypingTestInput(t, service, 4, 8, "telegram", "", false)
	createTypingTestInput(t, service, 5, 0, "old-bot", "", true)
	createTypingTestInput(t, service, 6, 0, "wechat", "old-context", true)
	createTypingTestInput(t, service, 7, 0, "wechat", "current-context", true)
	createTypingTestInput(t, service, 8, 0, "wechat", "queued-context", false)
	createTypingTestInput(t, service, 9, 0, "paused", "paused-context", true)
	createTypingTestInput(t, service, 10, 0, "other-account", "unrelated-context", true)
	createTypingTestInput(t, service, 11, legacyTypingInput, "legacy", "59", true)

	routes, err := service.typingRoutes(t.Context(), "one", typingTestTurn)
	if err != nil {
		t.Fatal(err)
	}
	want := map[typingDestination]wire.TypingOptions{
		{bindingID: "telegram"}:             {},
		{bindingID: "telegram", topicID: 7}: {TopicID: 7},
		{bindingID: "wechat"}:               {ContextToken: "current-context"},
	}
	if len(routes) != len(want) {
		t.Fatalf("found %d typing routes, want %d", len(routes), len(want))
	}
	for key, options := range want {
		if route, ok := routes[key]; !ok || route.options != options {
			t.Errorf("wrong typing route for %+v", key)
		}
	}
}

type typingTestEvent struct {
	peer, action string
	options      wire.TypingOptions
}

type typingTestAdapter struct{ events chan typingTestEvent }

func (a typingTestAdapter) Run(context.Context, func(context.Context, wire.Inbound) error) {}
func (a typingTestAdapter) Username() string                                               { return "typing_bot" }
func (a typingTestAdapter) ForPeer(peer string) wire.Sender {
	return typingTestPeer{events: a.events, peer: peer}
}

type typingTestPeer struct {
	events  chan typingTestEvent
	peer    string
	options wire.TypingOptions
}

func (p typingTestPeer) Send(context.Context, wire.SendOptions, string) error { return nil }

func (p typingTestPeer) Typing(ctx context.Context, options wire.TypingOptions) (wire.TypingSession, error) {
	p.options = options
	return p, p.record(ctx, "setup")
}

func (p typingTestPeer) SetTyping(ctx context.Context, started bool) error {
	if started {
		return p.record(ctx, "start")
	}
	return p.record(ctx, "stop")
}

func (p typingTestPeer) record(ctx context.Context, action string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case p.events <- typingTestEvent{peer: p.peer, action: action, options: p.options}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestChannelTypingRefreshesAndClears(t *testing.T) {
	service := newTypingTestService(t)
	createTypingTestBinding(t, service, "telegram", "one", "42", "123", channelbinding.PlatformTelegram, true)
	createTypingTestInput(t, service, 1, 7, "telegram", "", true)
	createTypingTestInput(t, service, 2, 7, "telegram", "", true)
	events := make(chan typingTestEvent, 32)
	service.telegram.adapter = typingTestAdapter{events: events}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.trackTyping(ctx, "one", typingTestTurn, 25*time.Millisecond, 30*time.Millisecond)
	}()
	defer func() {
		cancel()
		<-done
	}()
	next := func() string {
		t.Helper()
		select {
		case event := <-events:
			if event.peer != "42" || event.options.TopicID != 7 {
				t.Fatalf("wrong typing destination: %+v", event)
			}
			return event.action
		case <-time.After(3 * time.Second):
			t.Fatal("no typing action")
			return ""
		}
	}
	awaitStop := func() {
		t.Helper()
		for {
			if action := next(); action != "start" {
				if action != "stop" {
					t.Fatalf("got %q while awaiting typing cancellation", action)
				}
				return
			}
		}
	}
	for _, want := range []string{"setup", "start", "start"} {
		if got := next(); got != want {
			t.Fatalf("got typing action %q, want %q", got, want)
		}
	}
	if err := service.database.ChannelBinding.UpdateOneID("telegram").SetCredential([]byte("replaced")).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	awaitStop()
	for _, want := range []string{"setup", "start"} {
		if got := next(); got != want {
			t.Fatalf("got typing action %q after replacing credentials, want %q", got, want)
		}
	}
	if err := service.database.ChannelBinding.UpdateOneID("telegram").SetEnabled(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	awaitStop()
	if err := service.database.ChannelBinding.UpdateOneID("telegram").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"setup", "start"} {
		if got := next(); got != want {
			t.Fatalf("got typing action %q after enabling, want %q", got, want)
		}
	}
	cancel()
	awaitStop()
	<-done
	if len(events) != 0 {
		t.Fatal("typing continued after cancellation")
	}
}
