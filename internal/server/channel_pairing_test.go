package server

import (
	"encoding/base64"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"clara/internal/channel"
	"clara/internal/db/ent/channelbinding"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"connectrpc.com/connect"
)

func TestChannelPairingRPC(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	app := fixture.app
	cfg := app.Auth.Config
	cfg.SecretsConfigKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	cfg.TelegramBotToken = "123456:abc_def-GHIJKLMNOPQRSTuvwxyz"
	cfg.TelegramAPIID = 123456
	cfg.TelegramAPIHash = "0123456789abcdef0123456789abcdef"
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
	client := cloudv1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc", connect.WithProtoJSON())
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

func TestRetiredWeComChannelRPC(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	app := fixture.app
	ctx := t.Context()
	database := app.Auth.DB
	const bindingID, pairingID = "retired-channel", "legacy-pairing"
	const retiredCredential = "retired:" + bindingID
	if err := database.ChannelBinding.Create().SetID(bindingID).SetAccountID("one").SetPlatform(channelbinding.PlatformWecom).
		SetPeer("legacy-peer").SetCredential([]byte(retiredCredential)).SetCredentialHash(retiredCredential).SetEnabled(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := database.ChannelPairing.Create().SetID(pairingID).SetAccountID("one").SetPlatform("wecom").
		SetBotID("legacy-bot").SetCodeHash("legacy-hash").SetExpiresAt(time.Now().Add(-time.Hour).UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := app.Auth.Config
	channels, err := channel.New(database, app.Blobs, nil, cfg, app.Log)
	if err != nil {
		t.Fatal(err)
	}
	app.Channels = channels
	if err := channels.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(host.Close)
	client := cloudv1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	owner := fixture.token["one"]

	listed, err := client.ListChannels(ctx, preferenceRequest(&v1.ListChannelsRequest{}, owner))
	if err != nil || len(listed.Msg.Channels) != 0 || len(listed.Msg.Bots) != 0 {
		t.Fatalf("retired channel listed: %v, %v", listed, err)
	}
	if _, err := client.CreateChannelPairing(ctx, preferenceRequest(&v1.CreateChannelPairingRequest{Platform: "wecom"}, owner)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("pairing with retired platform: %v", err)
	}
	if _, err := client.CreateChannelPairing(ctx, preferenceRequest(&v1.CreateChannelPairingRequest{Platform: "telegram"}, owner)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("pairing with unconfigured Telegram bot: %v", err)
	}
	checked, err := client.CheckChannelPairing(ctx, preferenceRequest(&v1.CheckChannelPairingRequest{Id: pairingID}, owner))
	if err != nil || checked.Msg.Status != "expired" {
		t.Fatalf("legacy pairing status: %v, %v", checked, err)
	}
	if _, err := client.PutChannel(ctx, preferenceRequest(&v1.PutChannelRequest{
		Channel: &v1.Channel{Id: bindingID, Enabled: true},
	}, owner)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("enable retired channel: %v", err)
	}
	if _, err := client.DeleteChannel(ctx, preferenceRequest(&v1.DeleteChannelRequest{Id: bindingID}, owner)); err != nil {
		t.Fatal(err)
	}
	stored, err := database.ChannelBinding.Get(ctx, bindingID)
	if err != nil || stored.Enabled || stored.CredentialHash != retiredCredential {
		t.Fatalf("removed channel binding history: %v, %v", stored, err)
	}
}
