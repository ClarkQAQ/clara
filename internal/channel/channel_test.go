package channel

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara-cloud/ent/message"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil"
	"clara-cloud/internal/testutil/postgresfixture"
	"github.com/gorilla/websocket"
)

func TestWeComRoundTripAndDurableOutbox(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testWeComRoundTrip(t, "") })
	t.Run("Postgres", func(t *testing.T) { testWeComRoundTrip(t, postgresfixture.DSN(t)) })
}

func testWeComRoundTrip(t *testing.T, dsn string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	output := make(chan string, 1)
	var code string
	upgrader := websocket.Upgrader{}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer socket.Close()
		var sub struct {
			Cmd     string
			Headers map[string]string
			Body    map[string]string
		}
		if err := socket.ReadJSON(&sub); err != nil {
			t.Error(err)
			return
		}
		if sub.Cmd != "aibot_subscribe" || sub.Body["bot_id"] != "bot" || sub.Body["secret"] != "secret" {
			t.Errorf("bad subscription: %v", sub.Cmd)
			return
		}
		if err := socket.WriteJSON(map[string]any{"headers": sub.Headers, "errcode": 0}); err != nil {
			t.Error(err)
			return
		}
		if err := socket.WriteJSON(map[string]any{"cmd": "aibot_msg_callback", "headers": map[string]string{"req_id": "fixture-pairing"},
			"body": map[string]any{"msgid": "pairing", "chatid": "test-peer", "chattype": "single", "text": map[string]string{"content": code}}}); err != nil {
			t.Error(err)
			return
		}
		for range 2 {
			if err := socket.WriteJSON(map[string]any{"cmd": "aibot_msg_callback", "headers": map[string]string{"req_id": "fixture-1"},
				"body": map[string]any{"msgid": "unique", "chatid": "test-peer", "chattype": "single", "text": map[string]string{"content": "channel fixture"}}}); err != nil {
				t.Error(err)
				return
			}
		}
		for {
			var message struct {
				Cmd     string
				Headers map[string]string
				Body    struct {
					ChatID   string `json:"chatid"`
					Markdown map[string]string
				}
			}
			if err := socket.ReadJSON(&message); err != nil {
				return
			}
			if message.Cmd == "aibot_send_msg" && message.Body.ChatID == "test-peer" {
				select {
				case output <- message.Body.Markdown["content"]:
				default:
				}
			}
			_ = socket.WriteJSON(map[string]any{"headers": message.Headers, "errcode": 0})
		}
	}))
	defer fixture.Close()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		WeComSocketURL: "ws" + strings.TrimPrefix(fixture.URL, "http"), WeComBotID: "bot", WeComSecret: "secret"}
	database, err := entstore.Initialize(ctx, entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := testutil.Account(ctx, database, "test", "channel@test.local"); err != nil {
		t.Fatal(err)
	}
	blobs, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, blobs, nil, agent.Demo{}, 2, slog.Default())
	channels, err := New(database, blobs, agents.Clara, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	pairing, err := channels.CreatePairing(ctx, "test", "wecom")
	if err != nil {
		t.Fatal(err)
	}
	code = pairing.Code
	workers, stop := context.WithCancel(ctx)
	agentDone, channelDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(agentDone); agents.Run(workers) }()
	go func() { defer close(channelDone); channels.Run(workers) }()
	defer func() { stop(); <-agentDone; <-channelDone }()
	select {
	case answer := <-output:
		if answer != "Demo reply: channel fixture" {
			t.Fatalf("answer %q", answer)
		}
	case <-ctx.Done():
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		runs, err := database.Run.Query().All(check)
		if err == nil {
			for _, run := range runs {
				t.Logf("run %s: state=%s error=%q", run.ID, run.State, run.Error)
			}
		}
		deliveries, deliveryErr := database.ChannelDelivery.Query().Count(check)
		t.Fatalf("missing WeCom delivery: %d run(s), %d outbox row(s), lookup errors: %v %v", len(runs), deliveries, err, deliveryErr)
	}
	for {
		delivery, err := database.ChannelDelivery.Query().Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		count, err := database.Message.Query().Where(message.RoleEQ("channel")).Count(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("duplicate inbound messages: %d", count)
		}
		if delivery.State == "delivered" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("send acknowledgment not persisted")
		case <-time.After(20 * time.Millisecond):
		}
	}
	stored, err := database.ChannelBinding.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stored.BotID != "bot" || stored.Peer != "test-peer" || !strings.HasPrefix(string(stored.Credential), "route") {
		t.Fatalf("unexpected shared Bot route: %v", stored)
	}
}
