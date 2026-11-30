package server

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/testutil"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestComposerPreferencesAndQueueRPC(t *testing.T) {
	ctx := context.Background()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
	owner := seedServerAccount(t, ctx, database, "composer@test.local", false)
	other := seedServerAccount(t, ctx, database, "other-composer@test.local", false)
	token, err := accounts.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := accounts.Issue(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, nil, nil, agent.Demo{}, 2, slog.Default())
	app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
	result, err := app.UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{Composer: &v1.ComposerSettings{FollowupMode: "queue"}}, token))
	if err != nil {
		t.Fatal(err)
	}
	if result.Msg.Preferences.ComposerVersion != 1 || result.Msg.Preferences.Composer.FollowupMode != "queue" || result.Msg.Preferences.AppearanceVersion != 0 {
		t.Fatal("composer setting was not independent")
	}
	if result.Msg.Preferences.Composer.ShowContextUsage != nil {
		t.Fatal("legacy composer preferences should leave context usage at its default")
	}
	_, err = app.UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{Composer: &v1.ComposerSettings{FollowupMode: "steer"}}, token))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale preference accepted: %v", err)
	}
	_, err = app.UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{Composer: &v1.ComposerSettings{FollowupMode: "invalid"}, Version: 1}, token))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("invalid preference accepted: %v", err)
	}
	isolated, err := app.GetPreferences(ctx, preferenceRequest(&v1.GetPreferencesRequest{}, foreign))
	if err != nil {
		t.Fatal(err)
	}
	if isolated.Msg.Preferences.Composer != nil {
		t.Fatal("composer preference leaked across accounts")
	}
	// Unrelated preference writes preserve the editor mode and its version.
	updated, err := app.UpdateAppearance(ctx, preferenceRequest(&v1.UpdateAppearanceRequest{Appearance: appearanceFixture()}, token))
	if err != nil {
		t.Fatal(err)
	}
	if updated.Msg.Preferences.Composer.FollowupMode != "queue" || updated.Msg.Preferences.ComposerVersion != 1 {
		t.Fatal("appearance overwrote composer")
	}
	result, err = app.UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "queue", ShowContextUsage: proto.Bool(false)}, Version: 1,
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	if settings := result.Msg.Preferences.Composer; settings.ShowContextUsage == nil || settings.GetShowContextUsage() || settings.FollowupMode != "queue" {
		t.Fatalf("disabling context usage changed other composer preferences: %v", settings)
	}
	_, err = app.UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "queue", ShowContextUsage: proto.Bool(true)}, Version: 1,
	}, token))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale context usage update accepted: %v", err)
	}
	result, err = app.UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "steer"}, Version: 2,
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	if settings := result.Msg.Preferences.Composer; settings.ShowContextUsage == nil || settings.GetShowContextUsage() || settings.FollowupMode != "steer" {
		t.Fatalf("old client overwrote context usage preference: %v", settings)
	}
	result, err = app.UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "steer", ShowContextUsage: proto.Bool(true)}, Version: 3,
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	if settings := result.Msg.Preferences.Composer; !settings.GetShowContextUsage() || settings.FollowupMode != "steer" {
		t.Fatalf("re-enabling context usage changed other composer preferences: %v", settings)
	}
	c, err := agents.Create(ctx, owner.ID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	first, err := app.SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: c.ID, Text: "first", RequestId: "one", Mode: "steer"}, token))
	if err != nil {
		t.Fatal(err)
	}
	queued, err := app.SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: c.ID, Text: "queued", RequestId: "two", Mode: "queue"}, token))
	if err != nil {
		t.Fatal(err)
	}
	if first.Msg.MessageId == "" || queued.Msg.Status != "queued" {
		t.Fatal("submission status missing")
	}
	snapshot, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: c.ID}, token))
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Msg.Messages) != 1 || len(snapshot.Msg.Queue.Messages) != 1 {
		t.Fatal("queue was not separate from timeline")
	}
	_, err = app.GetMessageQueue(ctx, preferenceRequest(&v1.GetMessageQueueRequest{Id: c.ID}, foreign))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("queue leaked: %v", err)
	}
	_, err = app.UpdateMessageQueue(ctx, preferenceRequest(&v1.UpdateMessageQueueRequest{Id: c.ID, MessageId: queued.Msg.MessageId, Action: "remove", Version: snapshot.Msg.Queue.Version - 1}, token))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale queue mutation accepted: %v", err)
	}
	_, err = app.StopTurn(ctx, preferenceRequest(&v1.StopTurnRequest{Id: c.ID, TurnId: first.Msg.TurnId}, token))
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: c.ID, Text: "new", RequestId: "three", Mode: "steer"}, token))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("paused queue send accepted without decision: %v", err)
	}
}
