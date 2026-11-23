package server

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara-cloud/ent/conversation"
	"clara-cloud/ent/message"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/channel"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
	"github.com/gorilla/websocket"
)

func TestChannelPairingRPC(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	app := fixture.app
	cfg := app.Auth.Config
	cfg.SecretsConfigKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	cfg.TelegramBotToken = "123456:abc_def-GHIJKLMNOPQRSTuvwxyz"
	channels, err := channel.New(app.Auth.DB, app.Blobs, nil, cfg, app.Log)
	if err != nil {
		t.Fatal(err)
	}
	app.Channels = channels
	ctx := t.Context()
	if err := channels.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(host.Close)
	client := clarav1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc", connect.WithProtoJSON())
	owner, other := fixture.token["one"], fixture.token["two"]

	listed, err := client.ListChannels(ctx, preferenceRequest(&v1.ListChannelsRequest{}, owner))
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Msg.Channels) != 0 || len(listed.Msg.Bots) != 1 || listed.Msg.Bots[0].Platform != "telegram" || strings.Contains(listed.Msg.String(), cfg.TelegramBotToken) {
		t.Fatal("unexpected public channel configuration")
	}
	create := &v1.CreateChannelPairingRequest{Platform: "telegram"}
	if _, err := client.CreateChannelPairing(ctx, connect.NewRequest(create)); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated pairing creation: %v", err)
	}
	if _, err := client.CreateChannelPairing(ctx, preferenceRequest(&v1.CreateChannelPairingRequest{Platform: "wecom"}, owner)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("pairing with unconfigured bot: %v", err)
	}
	if _, err := client.PutChannel(ctx, preferenceRequest(&v1.PutChannelRequest{
		Channel: &v1.Channel{Platform: "telegram", Peer: "123456", Enabled: true}, Credential: cfg.TelegramBotToken,
	}, owner)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("manual Telegram binding: %v", err)
	}
	issue := func() *v1.CreateChannelPairingResponse {
		t.Helper()
		result, err := client.CreateChannelPairing(ctx, preferenceRequest(create, owner))
		if err != nil {
			t.Fatal(err)
		}
		if result.Header().Get("Cache-Control") != "no-store" || result.Msg.Id == "" || !regexp.MustCompile(`^[23456789ABCDEFGHJKLMNPQRSTUVWXYZ]{8}$`).MatchString(result.Msg.Code) {
			t.Fatal("invalid pairing response or cache policy")
		}
		remaining := time.Until(time.UnixMilli(result.Msg.ExpiresAt))
		if remaining < 29*time.Minute || remaining > 30*time.Minute {
			t.Fatalf("unexpected pairing lifetime: %v", remaining)
		}
		return result.Msg
	}
	check := func(id, want string) {
		t.Helper()
		result, err := client.CheckChannelPairing(ctx, preferenceRequest(&v1.CheckChannelPairingRequest{Id: id}, owner))
		if err != nil || result.Msg.Status != want {
			t.Fatalf("pairing status: got %v, %v, want %s", result, err, want)
		}
	}
	first := issue()
	check(first.Id, "pending")
	if _, err := client.CheckChannelPairing(ctx, preferenceRequest(&v1.CheckChannelPairingRequest{Id: first.Id}, other)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account pairing lookup: %v", err)
	}
	second := issue()
	check(first.Id, "expired")
	check(second.Id, "pending")
}

func TestSharedWeComRoutesPairedChats(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	app := fixture.app
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	chats := []struct {
		account, peer, kind, sender, text, code string
	}{
		{account: "one", peer: "private-peer", kind: "single", sender: "private-peer", text: "WeCom private message"},
		{account: "two", peer: "group-peer", kind: "group", sender: "group-member", text: "WeCom group message"},
	}
	confirmations := make(chan string, 4)
	deliveries := make(chan string, 4)
	codesReady := make(chan struct{})
	var connections atomic.Int32
	upgrader := websocket.Upgrader{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer socket.Close()
		if connections.Add(1) != 1 {
			t.Error("enterprise WeChat opened more than one connection")
			return
		}
		type frame struct {
			Cmd     string
			Headers map[string]string
			Body    struct {
				BotID    string `json:"bot_id"`
				Secret   string
				ChatID   string `json:"chatid"`
				ChatType string `json:"chattype"`
				Markdown struct{ Content string }
			}
		}
		var subscription frame
		if err := socket.ReadJSON(&subscription); err != nil {
			t.Error(err)
			return
		}
		if subscription.Cmd != "aibot_subscribe" || subscription.Body.BotID != "fixture-bot" || subscription.Body.Secret != "fixture-secret" {
			t.Error("unexpected shared bot subscription")
			return
		}
		ack := func(headers map[string]string) error {
			return socket.WriteJSON(map[string]any{"headers": headers, "errcode": 0})
		}
		if err := ack(subscription.Headers); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-codesReady:
		case <-ctx.Done():
			return
		}
		for _, chat := range chats {
			callback := func(suffix, content string) error {
				key := chat.peer + suffix
				return socket.WriteJSON(map[string]any{
					"cmd": "aibot_msg_callback", "headers": map[string]string{"req_id": key},
					"body": map[string]any{
						"msgid": key, "chatid": chat.peer, "chattype": chat.kind, "msgtype": "text",
						"from": map[string]string{"userid": chat.sender}, "text": map[string]string{"content": content},
					},
				})
			}
			code := chat.code
			if chat.kind == "group" {
				code = "@Clara " + code
			}
			if err := callback("-pair", code); err != nil {
				t.Error(err)
				return
			}
			if err := callback("-chat", chat.text); err != nil {
				t.Error(err)
				return
			}
		}
		for ctx.Err() == nil {
			var output frame
			if err := socket.ReadJSON(&output); err != nil {
				return
			}
			if err := ack(output.Headers); err != nil {
				return
			}
			switch output.Cmd {
			case "aibot_respond_msg":
				select {
				case confirmations <- output.Headers["req_id"]:
				case <-ctx.Done():
				}
			case "aibot_send_msg":
				select {
				case deliveries <- output.Body.ChatID + "/" + output.Body.ChatType + "/" + output.Body.Markdown.Content:
				case <-ctx.Done():
				}
			}
		}
	}))
	t.Cleanup(upstream.Close)

	cfg := app.Auth.Config
	cfg.SecretsConfigKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	cfg.WeComBotID = "fixture-bot"
	cfg.WeComSecret = "fixture-secret"
	cfg.WeComSocketURL = "ws" + strings.TrimPrefix(upstream.URL, "http")
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, agent.Demo{}, 2, app.Log)
	channels, err := channel.New(app.Auth.DB, app.Blobs, app.Agents.Clara, cfg, app.Log)
	if err != nil {
		t.Fatal(err)
	}
	app.Channels = channels
	if err := channels.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(host.Close)
	client := clarav1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	for i := range chats {
		result, err := client.CreateChannelPairing(ctx, preferenceRequest(&v1.CreateChannelPairingRequest{Platform: "wecom"}, fixture.token[chats[i].account]))
		if err != nil {
			t.Fatal(err)
		}
		chats[i].code = result.Msg.Code
	}
	close(codesReady)
	var workers sync.WaitGroup
	workers.Go(func() { app.Agents.Run(ctx) })
	workers.Go(func() { channels.Run(ctx) })
	defer func() { cancel(); workers.Wait() }()

	collect := func(events <-chan string) map[string]bool {
		t.Helper()
		got := make(map[string]bool, len(chats))
		for range chats {
			select {
			case event := <-events:
				got[event] = true
			case <-ctx.Done():
				t.Fatalf("missing enterprise WeChat events, got %v", got)
			}
		}
		return got
	}
	confirmed, delivered := collect(confirmations), collect(deliveries)
	for _, chat := range chats {
		if !confirmed[chat.peer+"-pair"] || !delivered[chat.peer+"/"+chat.kind+"/Demo reply: "+chat.text] {
			t.Fatalf("wrong enterprise WeChat route for %s: confirmations %v, deliveries %v", chat.peer, confirmed, delivered)
		}
		listed, err := client.ListChannels(ctx, preferenceRequest(&v1.ListChannelsRequest{}, fixture.token[chat.account]))
		if err != nil || len(listed.Msg.Channels) != 1 || listed.Msg.Channels[0].Peer != chat.peer {
			t.Fatalf("unexpected binding for %s: %v, %v", chat.account, listed, err)
		}
		messages, err := app.Auth.DB.Message.Query().Where(message.RoleEQ("channel"), message.HasConversationWith(conversation.AccountIDEQ(chat.account))).All(ctx)
		if err != nil || len(messages) != 1 || messages[0].Body != chat.text {
			t.Fatalf("wrong Clara input for %s: %v, %v", chat.account, messages, err)
		}
	}
}
