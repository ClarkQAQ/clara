package channel

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/conversation"
	"clara/internal/config"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/channels/cloud/wire"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/postgresfixture"
)

func pairingService(t *testing.T, dsn string, inbound InboundAgent) (*Service, config.Env) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		TelegramBotToken: "123:" + strings.Repeat("a", 25), TelegramAPIID: 1, TelegramAPIHash: "test-api-hash"}
	database, err := store.Initialize(ctx, store.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	billingfixture.Enable(t, database, 0)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	service, err := New(database, nil, inbound, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return service, cfg
}

func TestSharedPairingLifecycle(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testSharedPairing(t, "") })
	t.Run("Postgres", func(t *testing.T) { testSharedPairing(t, postgresfixture.DSN(t)) })
}

func TestChannelBindingSuspendedWithoutPersonalAgent(t *testing.T) {
	ctx := t.Context()
	incoming := &pairingAgent{}
	s, _ := pairingService(t, "", incoming)
	link, err := s.CreatePairing(ctx, "one", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if _, ack, err := s.claimPairing(ctx, "123", "peer", link.Code, true); err != nil || ack == "" {
		t.Fatalf("pairing: %q, %v", ack, err)
	}
	catalog := billing.Service{DB: s.database}
	settings, err := catalog.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Tiers[0].Rights.PersonalAgent = false
	settings, err = catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePairing(ctx, "one", "telegram"); !errors.Is(err, host.ErrPersonalAgent) {
		t.Fatalf("pairing while suspended: %v", err)
	}
	if bindings, err := s.enabled(ctx); err != nil || len(bindings) != 0 {
		t.Fatalf("suspended bindings: %v, %v", bindings, err)
	}
	if err := s.botInbound(ctx, wire.Inbound{ID: "ignored", Peer: "peer", Text: "test"}); err != nil || len(incoming.messages) != 0 {
		t.Fatalf("suspended channel input: %v, %v", incoming.messages, err)
	}
	settings.Tiers[0].Rights.PersonalAgent = true
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	if err := s.botInbound(ctx, wire.Inbound{ID: "resumed", Peer: "peer", Text: "test"}); err != nil || len(incoming.messages) != 1 {
		t.Fatalf("restored channel input: %v, %v", incoming.messages, err)
	}
}

func testSharedPairing(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	service, _ := pairingService(t, dsn, nil)
	create := func(account string) Pairing {
		t.Helper()
		pairing, err := service.CreatePairing(ctx, account, "telegram")
		if err != nil {
			t.Fatal(err)
		}
		return pairing
	}
	check := func(account string, pairing Pairing, want string) {
		t.Helper()
		state, err := service.CheckPairing(ctx, account, pairing.ID)
		if err != nil || state != want {
			t.Fatalf("pairing state %q, want %q: %v", state, want, err)
		}
	}
	claim := func(bot, peer, code string, want bool) {
		t.Helper()
		known, ack, err := service.claimPairing(ctx, bot, peer, code, true)
		claimed := ack != ""
		if err != nil || !known || claimed != want {
			t.Fatalf("claim known=%v claimed=%v err=%v, want claim=%v", known, claimed, err, want)
		}
	}
	first := create("one")
	check("one", first, "pending")
	if _, err := service.CheckPairing(ctx, "two", first.ID); !ent.IsNotFound(err) {
		t.Fatalf("another account could read a pairing: %v", err)
	}
	second := create("one")
	check("one", first, "expired")
	if len(second.Code) != pairingLength || time.Until(time.UnixMilli(second.ExpiresAt)) < 29*time.Minute {
		t.Fatal("issued an invalid pairing code")
	}
	stored, err := service.database.ChannelPairing.Get(ctx, second.ID)
	if err != nil || stored.CodeHash != service.pairingHash(second.Code) {
		t.Fatalf("the pairing digest was not persisted: %v", err)
	}
	claim("123", "peer", first.Code, false)
	claim("different-bot", "peer", second.Code, false)
	check("one", second, "pending")

	results := make(chan error, 2)
	claimed := make(chan string, 2)
	for _, peer := range []string{"first-peer", "second-peer"} {
		go func() {
			_, used, err := service.claimPairing(ctx, "123", peer, second.Code, true)
			claimed <- used
			results <- err
		}()
	}
	if err := errors.Join(<-results, <-results); err != nil {
		t.Fatal(err)
	}
	ack, secondAck := <-claimed, <-claimed
	if ack == "" {
		ack, secondAck = secondAck, ack
	}
	if ack != "已将此聊天关联到 "+chats.DefaultPersonalAgentName+"。" || secondAck != "" {
		t.Fatalf("expected one acknowledgement with the default personal Agent name, got %q and %q", ack, secondAck)
	}
	check("one", second, "confirmed")
	bindings, err := service.List(ctx, "one")
	if err != nil || len(bindings) != 1 || !bindings[0].Enabled {
		t.Fatalf("expected one active binding: %v %v", bindings, err)
	}
	binding := bindings[0]
	timeout := 91 * time.Second
	for _, value := range []*time.Duration{&timeout, nil, new(time.Duration)} {
		current, err := service.Put(ctx, "one", binding.ID, "", "", "", true, value)
		want := timeout
		if value != nil {
			want = *value
		}
		if err != nil || current.TransferTimeout != want {
			t.Fatalf("save timeout %v, %v", current, err)
		}
		stored, err := service.List(ctx, "one")
		if err != nil || len(stored) != 1 || stored[0].TransferTimeout != want {
			t.Fatalf("stored timeout: %v, %v", stored, err)
		}
	}
	timeout = -1
	if _, err := service.Put(ctx, "one", binding.ID, "", "", "", true, &timeout); !errors.Is(err, host.ErrInvalid) {
		t.Fatal("negative timeout was accepted")
	}
	if _, err := service.Put(ctx, "one", binding.ID, "wechat", "fake", "fake-token", true, nil); !ent.IsNotFound(err) {
		t.Fatalf("claimed Bot was manually reconfigured: %v", err)
	}
	if _, err := service.Put(ctx, "one", "", "telegram", "123", "bot-token", true, nil); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("manual Bot was accepted: %v", err)
	}
	if _, err := service.Put(ctx, "one", binding.ID, "", "", "", false, nil); err != nil {
		t.Fatal(err)
	}
	other := create("two")
	claim("123", binding.Peer, other.Code, false)
	check("two", other, "pending")
	if err := service.database.Account.UpdateOneID("two").SetDisabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	claim("123", "unbound", other.Code, false)
	if err := service.Delete(ctx, "one", binding.ID); err != nil {
		t.Fatal(err)
	}
	claim("123", binding.Peer, second.Code, false)
}

type pairingAgent struct {
	messages []string
	sources  []wire.InboundSource
}

func (*pairingAgent) Ensure(_ context.Context, account string) (*ent.Conversation, error) {
	return &ent.Conversation{ID: account}, nil
}

func (a *pairingAgent) SendChannel(_ context.Context, account, _ string, text, _, _, _ string, _ []byte, _ []chatlog.MessageAttachment, source *wire.InboundSource, _ *wire.InboundMetadata) (string, error) {
	switch text {
	case "unavailable":
		return "", host.ErrPersonalAgent
	case "broken":
		return "", errors.New("database failure")
	}
	a.messages = append(a.messages, account+":"+text)
	a.sources = append(a.sources, *source)
	return "run", nil
}

func TestSharedBotRoutesDirectedGroupMessages(t *testing.T) {
	ctx := t.Context()
	incoming := &pairingAgent{}
	service, _ := pairingService(t, "", incoming)
	if err := service.database.Conversation.Create().SetID("personal-agent").SetAccountID("one").
		SetKind(conversation.KindClara).SetTitle("\u70b9\u70b9").SetUpdatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	first, err := service.CreatePairing(ctx, "one", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	collected := false
	var answers []string
	deliver := func(message wire.Inbound) error { return service.botInbound(ctx, message) }
	code := wire.Inbound{ID: "pair", Peer: "group", Text: first.Code, PairingText: strings.ToLower(first.Code), Group: true,
		Collect: func(context.Context) ([]wire.File, error) {
			collected = true
			return nil, nil
		},
		Respond: func(_ context.Context, answer string) error {
			answers = append(answers, answer)
			return nil
		},
	}
	if err := deliver(code); err != nil || len(answers) != 0 {
		t.Fatalf("bare group code was processed: %v %v", answers, err)
	}
	if err := service.database.AccountPreference.Create().SetAccountID("one").SetLocale("en").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	code.Directed, code.PairingCommand = true, true
	if err := errors.Join(deliver(code), deliver(code)); err != nil || len(answers) != 1 || answers[0] != "Linked this chat to \u70b9\u70b9." || collected {
		t.Fatalf("group pairing failed or was delivered: %v %v %v", answers, collected, err)
	}
	second, err := service.CreatePairing(ctx, "two", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if err := deliver(wire.Inbound{ID: "pair", Peer: "private", Text: second.Code, PairingText: second.Code, Respond: code.Respond}); err != nil {
		t.Fatal(err)
	}
	if len(answers) != 2 || answers[1] != "已将此聊天关联到 "+chats.DefaultPersonalAgentName+"。" {
		t.Fatalf("private pairing used another account's language: %q", answers)
	}
	groupSource := wire.InboundSource{Chat: wire.ChatGroup, SenderKind: wire.SenderUser, SenderID: "20", SenderName: "Alice"}
	for _, message := range []wire.Inbound{
		{ID: "ambient", Peer: "group", Text: "ambient", Group: true},
		{ID: "unavailable", Peer: "group", Text: "unavailable", Group: true, Directed: true},
		{ID: "other", Peer: "private", Text: "second"},
		{ID: "first", Peer: "group", Text: "first", Group: true, Directed: true, Source: groupSource},
	} {
		if err := deliver(message); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(incoming.messages, ","); got != "two:second,one:first" {
		t.Fatalf("incorrect message routing: %q", got)
	}
	groupSource.Platform = "telegram"
	if len(incoming.sources) != 2 || incoming.sources[1] != groupSource {
		t.Fatalf("lost group message source: %+v", incoming.sources)
	}
	if err := deliver(wire.Inbound{ID: "broken", Peer: "private", Text: "broken"}); err == nil {
		t.Fatal("shared receiver failed to retry a storage error")
	}
}

func TestBotReplacementRetiresPreviousRoutes(t *testing.T) {
	ctx := t.Context()
	service, cfg := pairingService(t, "", nil)
	database := service.database
	code, err := service.CreatePairing(ctx, "one", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if _, ack, err := service.claimPairing(ctx, "123", "old-peer", code.Code, true); err != nil || ack == "" {
		t.Fatalf("pair first bot: %q %v", ack, err)
	}
	route, err := database.ChannelBinding.Query().Where(channelbinding.BotIDEQ("123")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelDelivery.Create().SetID("pending").SetBindingID(route.ID).SetTurnID("turn").SetSequence(1).
		SetCredential(route.Credential).SetBody("queued").SetReplyKey("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	unused, err := service.CreatePairing(ctx, "one", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	start := func(want int) *Service {
		t.Helper()
		restarted, err := New(database, nil, nil, cfg, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		if err := restarted.Prepare(ctx); err != nil {
			t.Fatal(err)
		}
		bindings, err := restarted.List(ctx, "one")
		if err != nil || len(bindings) != want {
			t.Fatalf("got %d visible bindings, want %d: %v", len(bindings), want, err)
		}
		return restarted
	}
	cfg.TelegramBotToken = "123:" + strings.Repeat("b", 25)
	rotated := start(1)
	state, err := rotated.CheckPairing(ctx, "one", unused.ID)
	if err != nil || state != "pending" {
		t.Fatalf("token rotation invalidated pairing: %q %v", state, err)
	}
	cfg.TelegramBotToken = "456:" + strings.Repeat("c", 25)
	start(0)
	retired := "retired:" + route.ID
	previous, err := database.ChannelBinding.Get(ctx, route.ID)
	if err != nil || previous.Enabled || previous.BotID != "" || string(previous.Credential) != retired {
		t.Fatalf("previous route was not retired: %v %v", previous, err)
	}
	delivery, err := database.ChannelDelivery.Get(ctx, "pending")
	if err != nil || delivery.State != "canceled" || string(delivery.Credential) != retired {
		t.Fatalf("previous delivery was not retired: %v %v", delivery, err)
	}
	cfg.TelegramBotToken = "123:" + strings.Repeat("b", 25)
	restored := start(0)
	state, err = restored.CheckPairing(ctx, "one", unused.ID)
	if err != nil || state != "expired" {
		t.Fatalf("replacement left an earlier Bot's pairing available: %q %v", state, err)
	}
}

func TestBindingChangesAndSubscriptionDeadlines(t *testing.T) {
	ctx := t.Context()
	s, _ := pairingService(t, "", &pairingAgent{})
	changes, stop := s.database.WatchChannelBindings()
	defer stop()
	changed := func(want bool) {
		t.Helper()
		select {
		case <-changes:
			if !want {
				t.Fatal("connector cursor triggered binding rediscovery")
			}
		default:
			if want {
				t.Fatal("missing binding change")
			}
		}
	}
	link, err := s.CreatePairing(ctx, "one", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.claimPairing(ctx, "123", "peer", link.Code, true); err != nil {
		t.Fatal(err)
	}
	changed(true)
	binding := s.database.ChannelBinding.Query().OnlyX(ctx)
	binding.Update().SetCursor("cursor").ExecX(ctx)
	changed(false)
	// Both boundaries are in the past on the test clock, so a due timer
	// fires immediately without any polling or wall-clock sleeps.
	now := time.Now().Add(-time.Minute).UnixMilli()
	s.database.BillingSubscription.Create().SetAccountID("one").SetTierID("qa").SetTierName("qa").
		SetUnlimited(false).SetDefaultDurationMs(0).SetStartsAt(now + 1).SetEndsAt(now + 2).ExecX(ctx)
	changed(true)
	for _, at := range []int64{now, now + 1, now + 2} {
		deadline, err := s.nextBindingChange(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		if at == now+2 {
			if deadline != nil {
				t.Fatal("expired subscription left a pending timer")
			}
			continue
		}
		select {
		case <-deadline:
		case <-time.After(time.Second):
			t.Fatal("missing subscription deadline")
		}
	}
}
