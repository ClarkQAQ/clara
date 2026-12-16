package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"clara/internal/agent"
	"clara/internal/db/ent/agenttickrun"
	"clara/internal/db/ent/residentagent"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/runtimesettings"
	"connectrpc.com/connect"
)

func TestAgentTickSubscriptionsRPC(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 1<<20)
	app := fixture.app
	if err := app.Auth.Promote(ctx, "one@library.test"); err != nil {
		t.Fatal(err)
	}
	settings, err := runtimesettings.Open(ctx, app.Auth.DB)
	if err != nil {
		t.Fatal(err)
	}
	app.Auth.Settings = settings
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, nil, 1, app.Log)
	app.Agents.Settings = settings
	server := httptest.NewServer(app.Handler(app.Auth.Config))
	defer server.Close()
	client := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL+"/api/rpc")
	owner, other := fixture.token["one"], fixture.token["two"]

	if _, err := client.ListAgentTicks(ctx, connect.NewRequest(&v1.ListAgentTicksRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated Tick history: %v", err)
	}
	initial, err := client.GetRuntimeSettings(ctx, preferenceRequest(&v1.GetRuntimeSettingsRequest{}, owner))
	if err != nil || !initial.Msg.Settings.Agent.GetTickEnabled() || initial.Msg.Settings.Agent.GetTickInterval() != (2*time.Hour).String() {
		t.Fatalf("default Tick settings: %v, %v", initial, err)
	}
	current := initial.Msg.Settings
	configure := func(enabled *bool, interval *string) {
		t.Helper()
		current.Agent.TickEnabled, current.Agent.TickInterval = enabled, interval
		saved, err := client.UpdateRuntimeSettings(ctx, preferenceRequest(&v1.UpdateRuntimeSettingsRequest{
			Revision: current.Revision, Group: &v1.UpdateRuntimeSettingsRequest_Agent{Agent: current.Agent},
		}, owner))
		if err != nil {
			t.Fatal(err)
		}
		current = saved.Msg.Settings
	}
	configure(nil, new("12m"))
	created, err := client.PutTickSubscription(ctx, preferenceRequest(&v1.PutTickSubscriptionRequest{Target: "Clara releases"}, owner))
	if err != nil || created.Msg.GetSubscription().GetId() == "" {
		t.Fatalf("create subscription: %v", err)
	}
	key := created.Msg.Subscription.Id
	if _, err := client.PutTickSubscription(ctx, preferenceRequest(&v1.PutTickSubscriptionRequest{Id: key, Target: "other"}, other)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account update: %v", err)
	}
	if _, err := client.DeleteTickSubscription(ctx, preferenceRequest(&v1.DeleteTickSubscriptionRequest{Id: key}, other)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-account deletion: %v", err)
	}
	listed, err := client.ListTickSubscriptions(ctx, preferenceRequest(&v1.ListTickSubscriptionsRequest{}, other))
	if err != nil || len(listed.Msg.Subscriptions) != 0 {
		t.Fatalf("list subscriptions on other account: %v", err)
	}
	edited, err := client.PutTickSubscription(ctx, preferenceRequest(&v1.PutTickSubscriptionRequest{Id: key, Target: "https://example.test/releases"}, owner))
	if err != nil || edited.Msg.Subscription.Target != "https://example.test/releases" {
		t.Fatalf("edit subscription: %v", err)
	}
	status, err := client.ListAgentTicks(ctx, preferenceRequest(&v1.ListAgentTicksRequest{}, owner))
	if err != nil || status.Msg.Disabled || status.Msg.IntervalMs != (12*time.Minute).Milliseconds() || status.Msg.NextAt == 0 || status.Msg.NextAt > time.Now().UnixMilli() {
		t.Fatalf("check schedule: %v, %v", status, err)
	}
	configure(new(false), nil)
	status, err = client.ListAgentTicks(ctx, preferenceRequest(&v1.ListAgentTicksRequest{}, owner))
	if err != nil || !status.Msg.Disabled || status.Msg.NextAt != 0 || status.Msg.Paused {
		t.Fatalf("disabled Tick schedule: %v, %v", status, err)
	}
	listed, err = client.ListTickSubscriptions(ctx, preferenceRequest(&v1.ListTickSubscriptionsRequest{}, owner))
	if err != nil || len(listed.Msg.Subscriptions) != 1 || listed.Msg.Subscriptions[0].Id != key {
		t.Fatalf("disabled Tick subscriptions: %v, %v", listed, err)
	}
	configure(new(true), nil)
	status, err = client.ListAgentTicks(ctx, preferenceRequest(&v1.ListAgentTicksRequest{}, owner))
	if err != nil || status.Msg.Disabled || status.Msg.IntervalMs != (12*time.Minute).Milliseconds() {
		t.Fatalf("re-enabled Tick schedule: %v, %v", status, err)
	}
	if _, err := client.DeleteTickSubscription(ctx, preferenceRequest(&v1.DeleteTickSubscriptionRequest{Id: key}, owner)); err != nil {
		t.Fatal(err)
	}
}

func TestAgentTickDeliveriesRPC(t *testing.T) {
	fixture := testLibrary(t, 1<<20)
	app := fixture.app
	db := app.Auth.DB
	app.Agents = agent.New(db, app.Blobs, nil, nil, 1, app.Log)
	ctx := t.Context()
	owner, err := app.Agents.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	other, err := app.Agents.Clara.Ensure(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := app.Agents.Create(ctx, "one", "Ordinary chat", false)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-time.Minute).UnixMilli()
	finished := started + 100
	addTick := func(chat, key, legacy string, state agenttickrun.State) int64 {
		t.Helper()
		agentID, err := db.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(chat)).OnlyID(ctx)
		if err != nil {
			t.Fatal(err)
		}
		entry := db.AgentTickRun.Create().SetAgentID(agentID).SetKey(key).SetMessageID(legacy).
			SetTrigger(agenttickrun.TriggerScheduled).SetState(state).SetScheduledAt(started).SetStartedAt(started)
		if state != agenttickrun.StateRunning {
			entry.SetFinishedAt(finished)
		}
		row, err := entry.Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	addMessage := func(chat, turn, key, parent, role, channel, state string) int64 {
		t.Helper()
		row, err := db.Message.Create().SetConversationID(chat).SetTurnID(turn).SetKey(key).SetSendKey(parent).
			SetRole(role).SetBody("fixture").SetChannelLabel(channel).SetDeliveryState(state).SetCreatedAt(started).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}

	addTick(owner.ID, "legacy-tick", "legacy-notice", agenttickrun.StateCommitted)
	addTick(owner.ID, "foreign-notice-tick", "foreign-notice", agenttickrun.StateCommitted)
	running := addTick(owner.ID, "running-tick", "", agenttickrun.StateRunning)
	addTick(other.ID, "other-tick", "", agenttickrun.StateInterrupted)

	addMessage(owner.ID, "running-tick", "web-root", "", "assistant", "Web", "delivered")
	addMessage(owner.ID, "running-tick", "web-child", "web-root", "assistant", "Web", "delivered")
	pending := addMessage(owner.ID, "running-tick", "telegram-root", "", "assistant", "telegram · Peer", "pending")
	addMessage(owner.ID, "running-tick", "user-message", "", "user", "Web", "delivered")
	addMessage(owner.ID, "unrelated-turn", "unrelated-output", "", "assistant", "Web", "delivered")
	addMessage(owner.ID, "legacy-tick", "legacy-agent-send", "", "assistant", "Web", "delivered")
	addMessage(owner.ID, "", "legacy-notice", "", "assistant", "Web", "delivered")
	addMessage(ordinary.ID, "running-tick", "ordinary-output", "", "assistant", "Web", "delivered")
	addMessage(other.ID, "running-tick", "foreign-output", "", "assistant", "Web", "delivered")
	addMessage(other.ID, "", "foreign-notice", "", "assistant", "Web", "delivered")
	addMessage(other.ID, "other-tick", "other-own-output", "", "assistant", "Web", "delivered")

	server := httptest.NewServer(app.Handler(app.Auth.Config))
	defer server.Close()
	client := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL+"/api/rpc")
	read := func(account string) *v1.ListAgentTicksResponse {
		t.Helper()
		response, err := client.ListAgentTicks(ctx, preferenceRequest(&v1.ListAgentTicksRequest{}, fixture.token[account]))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg
	}
	checkDelivery := func(delivery *v1.AgentTickDelivery, id, channel, state string) {
		t.Helper()
		if delivery.GetMessageId() != id || delivery.GetChannel() != channel || delivery.GetState() != state {
			t.Fatalf("expected %s %s %s, got %v", id, channel, state, delivery)
		}
	}

	status := read("one")
	if !status.Running || len(status.Runs) != 3 || status.Runs[0].Id != "running-tick" || len(status.Runs[0].Deliveries) != 2 {
		t.Fatalf("running Tick with two send batches: %v", status)
	}
	checkDelivery(status.Runs[0].Deliveries[0], "web-root", "Web", "delivered")
	checkDelivery(status.Runs[0].Deliveries[1], "telegram-root", "telegram · Peer", "pending")
	if foreign := status.Runs[1]; foreign.Id != "foreign-notice-tick" || len(foreign.Deliveries) != 0 || foreign.NotificationState != "" {
		t.Fatalf("foreign legacy notice was returned: %v", foreign)
	}
	legacy := status.Runs[2]
	if legacy.Id != "legacy-tick" || len(legacy.Deliveries) != 2 || legacy.NotificationChannel != "Web" || legacy.NotificationState != "delivered" {
		t.Fatalf("legacy Tick delivery: %v", legacy)
	}
	checkDelivery(legacy.Deliveries[0], "legacy-agent-send", "Web", "delivered")
	checkDelivery(legacy.Deliveries[1], "legacy-notice", "Web", "delivered")

	if err := db.AgentTickRun.UpdateOneID(running).SetState(agenttickrun.StateInterrupted).SetFinishedAt(finished).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Message.UpdateOneID(pending).SetDeliveryState("delivered").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	status = read("one")
	if status.Running || status.Runs[0].State != "interrupted" || len(status.Runs[0].Deliveries) != 2 {
		t.Fatalf("interrupted Tick with two send batches: %v", status)
	}
	checkDelivery(status.Runs[0].Deliveries[1], "telegram-root", "telegram · Peer", "delivered")
	status = read("two")
	if len(status.Runs) != 1 || status.Runs[0].Id != "other-tick" || len(status.Runs[0].Deliveries) != 1 {
		t.Fatalf("other account sees its own Tick and delivery: %v", status)
	}
	checkDelivery(status.Runs[0].Deliveries[0], "other-own-output", "Web", "delivered")
}
