package channel

import (
	"context"
	"encoding/base64"
	"log/slog"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/message"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/channels/cloud/wire"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"clara/internal/testutil/postgresfixture"
)

type telegramDelivery struct {
	peer, reply, text string
	topic             int
}

type telegramFixture struct {
	updates    []wire.Inbound
	deliveries chan telegramDelivery
	errors     chan error
}

func (f *telegramFixture) Run(ctx context.Context, emit func(context.Context, wire.Inbound) error) {
	for _, update := range f.updates {
		if err := emit(ctx, update); err != nil {
			f.errors <- err
			return
		}
	}
	<-ctx.Done()
}

func (f *telegramFixture) Username() string { return "test_bot" }

func (f *telegramFixture) ForPeer(peer string) wire.Sender {
	return telegramPeerFixture{peer: peer, deliveries: f.deliveries}
}

type telegramPeerFixture struct {
	peer       string
	deliveries chan<- telegramDelivery
}

func (p telegramPeerFixture) Send(ctx context.Context, options wire.SendOptions, text string) error {
	select {
	case p.deliveries <- telegramDelivery{peer: p.peer, reply: options.ReplyKey, text: text, topic: options.TopicID}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type legacyForumSender struct {
	wire.Sender
	topic int
}

func (s legacyForumSender) ResolveTopic(_ context.Context, key string) (int, error) {
	if key == "9" {
		return s.topic, nil
	}
	return 0, nil
}

func TestTelegramRoundTripAndDurableOutbox(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testTelegramRoundTrip(t, "") })
	t.Run("Postgres", func(t *testing.T) { testTelegramRoundTrip(t, postgresfixture.DSN(t)) })
}

func testTelegramRoundTrip(t *testing.T, dsn string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20,
		SecretsConfigKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		TelegramBotToken: "123:" + strings.Repeat("a", 25), TelegramAPIID: 1, TelegramAPIHash: "test-api-hash"}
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
	blobs, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer blobs.Close()
	agents := agent.New(database, blobs, nil, demo.Fixture{}, 2, slog.Default())
	channels, err := New(database, blobs, agents.Conversations, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := channels.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	one, err := channels.CreatePairing(ctx, "one", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	two, err := channels.CreatePairing(ctx, "two", "telegram")
	if err != nil {
		t.Fatal(err)
	}
	private := wire.Inbound{ID: "17:7", Peer: "17", ReplyKey: "7", Text: "private fixture"}
	group := wire.Inbound{ID: "-1000000000042:9", Peer: "-1000000000042", ReplyKey: "9",
		Text: "group fixture", Group: true, Directed: true, Metadata: wire.InboundMetadata{TopicID: 4}}
	fixture := &telegramFixture{updates: []wire.Inbound{
		{ID: "17:6", Peer: private.Peer, PairingText: one.Code},
		{ID: "-1000000000042:8", Peer: group.Peer, PairingText: two.Code, Group: true, Directed: true, PairingCommand: true},
		private, private, group,
	}, deliveries: make(chan telegramDelivery, 2), errors: make(chan error, 1)}
	channels.telegram.adapter = fixture

	workers, stop := context.WithCancel(ctx)
	agentDone, channelDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(agentDone); agents.Workers.Run(workers) }()
	go func() { defer close(channelDone); channels.Run(workers) }()
	defer func() { stop(); <-agentDone; <-channelDone }()

	want := map[string]telegramDelivery{
		private.Peer: {peer: private.Peer, text: "Demo reply: " + private.Text},
		group.Peer:   {peer: group.Peer, topic: group.Metadata.TopicID, text: "Demo reply: " + group.Text},
	}
	for range 2 {
		select {
		case delivery := <-fixture.deliveries:
			if delivery != want[delivery.peer] {
				t.Fatalf("unexpected Telegram delivery: %+v", delivery)
			}
			delete(want, delivery.peer)
		case err := <-fixture.errors:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal("missing Telegram delivery")
		}
	}
	for {
		rows, err := database.ChannelDelivery.Query().All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 2 && rows[0].State == "delivered" && rows[1].State == "delivered" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("send acknowledgments were not persisted")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if count, err := database.Message.Query().Where(message.RoleEQ("channel")).Count(ctx); err != nil || count != 2 {
		t.Fatalf("got %d channel messages, want two: %v", count, err)
	}
	for account, peer := range map[string]string{"one": private.Peer, "two": group.Peer} {
		bindings, err := channels.List(ctx, account)
		if err != nil || len(bindings) != 1 || !bindings[0].Enabled || bindings[0].Peer != peer {
			t.Fatalf("unexpected route for %s: %+v %v", account, bindings, err)
		}
	}

	bindings, err := channels.List(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	binding := bindings[0]
	old, err := database.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(binding.ID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := database.Run.Get(ctx, old.TurnID)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := channels.seal(binding.ID, group.ReplyKey)
	if err != nil {
		t.Fatal(err)
	}
	old.ReplyKey = base64.RawStdEncoding.EncodeToString(sealed)
	old.Metadata = nil
	sender := legacyForumSender{Sender: fixture.ForPeer(group.Peer), topic: group.Metadata.TopicID}
	options, err := channels.deliveryOptions(ctx, binding, sender, old, turn.ConversationID)
	if err != nil || options.ReplyKey != "" || options.TopicID != group.Metadata.TopicID {
		t.Fatalf("legacy implicit quote still applied or lost its topic: %+v, %v", options, err)
	}
	if err := database.Message.Update().Where(message.KeyEQ(old.MessageID)).SetReplyTo("original-message").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	options, err = channels.deliveryOptions(ctx, binding, sender, old, turn.ConversationID)
	if err != nil || options.ReplyKey != group.ReplyKey || options.TopicID != group.Metadata.TopicID {
		t.Fatalf("legacy explicit quote or topic was lost: %+v, %v", options, err)
	}
}
