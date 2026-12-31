package server

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/ent/cloud/accountpreference"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/testutil"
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
	accounts := auth.Service{DB: database, Config: config.Env{Registration: true}}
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
	agents := agent.New(database, nil, nil, demo.Fixture{}, 2, slog.Default())
	app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
	result, err := app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{Composer: &v1.ComposerSettings{FollowupMode: "queue"}}, token))
	if err != nil {
		t.Fatal(err)
	}
	if result.Msg.Preferences.ComposerVersion != 1 || result.Msg.Preferences.Composer.FollowupMode != "queue" || result.Msg.Preferences.AppearanceVersion != 0 {
		t.Fatal("composer setting was not independent")
	}
	if settings := result.Msg.Preferences.Composer; settings.ShowContextUsage != nil || settings.ShowSwarmMode != nil || settings.ShowPersistentMode != nil {
		t.Fatal("legacy composer preferences should leave visibility settings at their defaults")
	}
	if settings := result.Msg.Preferences.Composer; settings.DisablePlanModeOnApproval != nil || settings.PromptSuggestions != nil {
		t.Fatal("legacy composer preferences should preserve omitted defaults")
	}
	_, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{Composer: &v1.ComposerSettings{FollowupMode: "steer"}}, token))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale preference accepted: %v", err)
	}
	_, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{Composer: &v1.ComposerSettings{FollowupMode: "invalid"}, Version: 1}, token))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("invalid preference accepted: %v", err)
	}
	isolated, err := app.endpoints().GetPreferences(ctx, preferenceRequest(&v1.GetPreferencesRequest{}, foreign))
	if err != nil {
		t.Fatal(err)
	}
	if isolated.Msg.Preferences.Composer != nil {
		t.Fatal("composer preference leaked across accounts")
	}
	for field, groups := range map[string]string{"showUltraMode": "toolGroups", "show_ultra_mode": "tool_groups"} {
		legacy := []byte(`{"followupMode":"queue","` + field + `":false,"` + groups + `":{"codemode":false,"terminal":false}}`)
		database.AccountPreference.Update().Where(accountpreference.AccountIDEQ(owner.ID)).SetComposer(legacy).ExecX(ctx)
		restored, err := app.endpoints().GetPreferences(ctx, preferenceRequest(&v1.GetPreferencesRequest{}, token))
		if err != nil || restored.Msg.Preferences.Composer.ShowSwarmMode == nil || restored.Msg.Preferences.Composer.GetShowSwarmMode() {
			t.Fatalf("lost saved visibility for %s: %v", field, err)
		}
	}
	// Unrelated preference writes preserve the editor mode and its version.
	updated, err := app.endpoints().UpdateAppearance(ctx, preferenceRequest(&v1.UpdateAppearanceRequest{Appearance: appearanceFixture()}, token))
	if err != nil {
		t.Fatal(err)
	}
	if updated.Msg.Preferences.Composer.FollowupMode != "queue" || updated.Msg.Preferences.ComposerVersion != 1 {
		t.Fatal("appearance overwrote composer")
	}
	result, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "queue", ShowContextUsage: proto.Bool(false), PromptSuggestions: proto.Bool(false)}, Version: 1,
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	if settings := result.Msg.Preferences.Composer; settings.ShowContextUsage == nil || settings.GetShowContextUsage() || settings.FollowupMode != "queue" {
		t.Fatalf("disabling context usage changed other composer preferences: %v", settings)
	}
	saved := database.AccountPreference.Query().Where(accountpreference.AccountIDEQ(owner.ID)).OnlyX(ctx)
	if strings.Contains(string(saved.Composer), "toolGroups") || strings.Contains(string(saved.Composer), "tool_groups") {
		t.Fatal("saving preferences retained obsolete tool switches")
	}
	_, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "queue", ShowContextUsage: proto.Bool(true)}, Version: 1,
	}, token))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale context usage update accepted: %v", err)
	}
	result, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "steer"}, Version: 2,
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	if settings := result.Msg.Preferences.Composer; settings.ShowContextUsage == nil || settings.GetShowContextUsage() || settings.FollowupMode != "steer" {
		t.Fatalf("old client overwrote context usage preference: %v", settings)
	}
	if settings := result.Msg.Preferences.Composer; settings.PromptSuggestions == nil || settings.GetPromptSuggestions() {
		t.Fatalf("old client overwrote disabled prompt suggestions: %v", settings)
	}
	result, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "steer", ShowContextUsage: proto.Bool(true)}, Version: 3,
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	if settings := result.Msg.Preferences.Composer; !settings.GetShowContextUsage() || settings.FollowupMode != "steer" {
		t.Fatalf("re-enabling context usage changed other composer preferences: %v", settings)
	}
	initial, err := app.endpoints().CreateConversation(ctx, preferenceRequest(&v1.CreateConversationRequest{}, token))
	if err != nil || !initial.Msg.GetConversation().GetPlanMode() {
		t.Fatalf("initial account default did not enable planning: %v", err)
	}
	result, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "steer", DefaultPlanMode: proto.Bool(false),
			DisablePlanModeOnApproval: proto.Bool(false),
			ShowSwarmMode:             proto.Bool(false), ShowPersistentMode: proto.Bool(true)}, Version: 4,
	}, token))
	if err != nil || result.Msg.GetPreferences().GetComposer().DefaultPlanMode == nil {
		t.Fatalf("explicitly disabled plan default was not saved: %v", err)
	}
	result, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "steer"}, Version: 5,
	}, token))
	if err != nil || result.Msg.GetPreferences().GetComposer().DefaultPlanMode == nil || result.Msg.GetPreferences().GetComposer().GetDefaultPlanMode() {
		t.Fatalf("an older client changed the plan default: %v", err)
	}
	if settings := result.Msg.Preferences.Composer; settings.ShowSwarmMode == nil || settings.GetShowSwarmMode() || !settings.GetShowPersistentMode() {
		t.Fatalf("an older client changed runtime visibility: %v", settings)
	}
	if settings := result.Msg.Preferences.Composer; settings.DisablePlanModeOnApproval == nil || settings.GetDisablePlanModeOnApproval() {
		t.Fatalf("an older client changed plan approval behavior: %v", settings)
	}
	result, err = app.endpoints().UpdateComposerSettings(ctx, preferenceRequest(&v1.UpdateComposerSettingsRequest{
		Composer: &v1.ComposerSettings{FollowupMode: "steer", ShowPersistentMode: proto.Bool(false),
			DisablePlanModeOnApproval: proto.Bool(true)}, Version: 6,
	}, token))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Msg.Preferences.Composer.GetDisablePlanModeOnApproval() {
		t.Fatal("re-enabling automatic plan mode exit was not saved")
	}
	if settings := result.Msg.Preferences.Composer; settings.ShowSwarmMode == nil || settings.GetShowSwarmMode() ||
		settings.ShowPersistentMode == nil || settings.GetShowPersistentMode() || !settings.GetShowContextUsage() {
		t.Fatalf("independent runtime visibility update failed: %v", settings)
	}
	override, err := app.endpoints().CreateConversation(ctx, preferenceRequest(&v1.CreateConversationRequest{PlanMode: proto.Bool(true)}, token))
	if err != nil || !override.Msg.GetConversation().GetPlanMode() {
		t.Fatalf("explicit conversation mode was not applied: %v", err)
	}
	c, err := agents.Conversations.Create(ctx, owner.ID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if c.PlanMode {
		t.Fatal("new conversation did not use the saved default")
	}
	first, err := app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: c.ID, Text: "first", RequestId: "one", Mode: "steer"}, token))
	if err != nil {
		t.Fatal(err)
	}
	queued, err := app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: c.ID, Text: "queued", RequestId: "two", Mode: "queue"}, token))
	if err != nil {
		t.Fatal(err)
	}
	if first.Msg.MessageId == "" || queued.Msg.Status != "queued" {
		t.Fatal("submission status missing")
	}
	snapshot, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: c.ID}, token))
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Msg.Messages) != 1 || len(snapshot.Msg.Queue.Messages) != 1 ||
		snapshot.Msg.Queue.Messages[0].Mode != "queue" || snapshot.Msg.Queue.Messages[0].SubmissionSequence <= 0 {
		t.Fatal("queue was not separate from timeline")
	}
	_, err = app.endpoints().GetMessageQueue(ctx, preferenceRequest(&v1.GetMessageQueueRequest{Id: c.ID}, foreign))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("queue leaked: %v", err)
	}
	_, err = app.endpoints().UpdateMessageQueue(ctx, preferenceRequest(&v1.UpdateMessageQueueRequest{Id: c.ID, MessageId: queued.Msg.MessageId, Action: "remove", Version: snapshot.Msg.Queue.Version - 1}, token))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale queue mutation accepted: %v", err)
	}
	steer, err := app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: c.ID, Text: "steering", RequestId: "guide", Mode: "steer"}, token))
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.endpoints().StopTurn(ctx, preferenceRequest(&v1.StopTurnRequest{Id: c.ID, TurnId: first.Msg.TurnId}, token))
	if err != nil {
		t.Fatal(err)
	}
	returned, err := app.endpoints().GetMessageQueue(ctx, preferenceRequest(&v1.GetMessageQueueRequest{Id: c.ID}, token))
	if err != nil || len(returned.Msg.Queue.Returned) != 2 || returned.Msg.Queue.Returned[0] != queued.Msg.MessageId || returned.Msg.Queue.Returned[1] != steer.Msg.MessageId {
		t.Fatalf("stop returns: %v %v", returned, err)
	}
	claim, err := app.endpoints().UpdateMessageQueue(ctx, preferenceRequest(&v1.UpdateMessageQueueRequest{Id: c.ID, Action: "take_all", Version: returned.Msg.Queue.Version, RequestId: "take-once"}, token))
	if err != nil || len(claim.Msg.Returned) != 2 || claim.Msg.Returned[0].Draft != "queued" || claim.Msg.Returned[1].Draft != "steering" || len(claim.Msg.Queue.Returned) != 0 {
		t.Fatalf("claim: %v %v", claim, err)
	}
	_, err = app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: c.ID, Text: "new", RequestId: "three", Mode: "steer"}, token))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("paused queue send accepted without decision: %v", err)
	}
}

func TestMessageRPCDecodedByteLimit(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, demo.Fixture{}, 1, slog.Default()).Services
	host := httptest.NewServer(app.Handler(app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc", connect.WithProtoJSON())
	ordinary, err := app.Agents.Conversations.Create(ctx, "one", "Long message", false)
	if err != nil {
		t.Fatal(err)
	}
	resident, err := app.Agents.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	limit := app.Blobs.Limits().MessageBytes
	for _, chat := range []string{ordinary.ID, resident.ID} {
		if _, err := app.Agents.Conversations.Submit(ctx, "one", chat, chats.SubmitInput{Text: "first"}); err != nil {
			t.Fatal(err)
		}
		send := func(text string, draft *string, key string) (string, error) {
			if chat == ordinary.ID {
				res, err := client.SendMessage(ctx, wikiRequest(fixture, "one", &v1.SendMessageRequest{Id: chat, Text: text, Draft: draft, RequestId: key, Mode: "queue"}))
				if err != nil {
					return "", err
				}
				return res.Msg.MessageId, nil
			}
			res, err := client.SendClaraMessage(ctx, wikiRequest(fixture, "one", &v1.SendClaraMessageRequest{Id: chat, Text: text, Draft: draft, RequestId: key, Mode: "queue"}))
			if err != nil {
				return "", err
			}
			return res.Msg.MessageId, nil
		}
		body := strings.Repeat("\"\\", limit/2)
		for _, key := range []string{"legacy", "new"} {
			var draft *string
			if key == "legacy" {
				draft = &body
			}
			message, err := send(body, draft, key)
			if err != nil {
				t.Fatalf("%s: %v", key, err)
			}
			if again, err := send(body, draft, key); err != nil || again != message {
				t.Fatalf("replay %s: %v", key, err)
			}
			queue, err := client.GetMessageQueue(ctx, wikiRequest(fixture, "one", &v1.GetMessageQueueRequest{Id: chat}))
			if err != nil {
				t.Fatal(err)
			}
			result, err := client.UpdateMessageQueue(ctx, wikiRequest(fixture, "one", &v1.UpdateMessageQueueRequest{Id: chat, Action: "withdraw", Version: queue.Msg.Queue.Version, MessageId: message}))
			if err != nil || result.Msg.GetWithdrawn().GetDraft() != body {
				t.Fatalf("withdraw %s: %v", key, err)
			}
		}
		if _, err := send(body+"x", nil, "over"); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("over limit: %v", err)
		}
	}
}
