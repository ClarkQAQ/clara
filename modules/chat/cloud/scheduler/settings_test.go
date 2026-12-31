package scheduler_test

import (
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	chats "clara/internal/selected/chat/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/settings/cloud"
)

func TestAgentAppliesRuntimeQuotas(t *testing.T) {
	ctx := t.Context()
	service := agenttest.New(t)
	initial := runtimesettings.Defaults()
	initial.Agent.MaxConcurrentTurns = 3
	initial.Agent.QuotaConcurrentTurns = 2
	settings, err := runtimesettings.OpenWithDefaults(ctx, service.DB, initial)
	if err != nil {
		t.Fatal(err)
	}
	service.Settings = settings
	saveLimits := func(site, account int) {
		t.Helper()
		if _, err := settings.Update(ctx, audit.Actor{Identity: "one"}, settings.Current().Revision, func(next *runtimesettings.Values) error {
			next.Agent.MaxConcurrentTurns = site
			next.Agent.QuotaConcurrentTurns = account
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	first, second := agenttest.OrdinaryTest(t, service), agenttest.OrdinaryTest(t, service)
	agenttest.SubmitTest(t, service, first.ID, "already running", "steer")
	current := agenttest.NextJob(t, service, first.ID)
	firstRun, stopFirst, ok := service.Scheduler.Acquire(ctx, current.Identity)
	if !ok {
		t.Fatal("failed to acquire the first turn")
	}
	defer stopFirst()

	saveLimits(3, 1)
	queued := turnstate.Job{Identity: turnstate.Identity{Turn: "next", Conversation: second.ID, Account: "one"}}
	if _, stop, ok := service.Scheduler.Acquire(ctx, queued.Identity); ok {
		stop()
		t.Fatal("accepted a second turn for an account at its new concurrency limit")
	}
	input := chats.SubmitInput{Text: "next message", RequestID: "next-message"}
	other := turnstate.Job{Identity: turnstate.Identity{Turn: "other", Conversation: "other-conversation", Account: "two"}}
	otherRun, stopOther, ok := service.Scheduler.Acquire(ctx, other.Identity)
	if !ok {
		t.Fatal("account concurrency limit blocked another account")
	}
	defer stopOther()

	saveLimits(1, 2)
	if firstRun.Err() != nil || otherRun.Err() != nil {
		t.Fatalf("changing concurrency canceled a running turn: %v, %v", firstRun.Err(), otherRun.Err())
	}
	if _, stop, ok := service.Scheduler.Acquire(ctx, queued.Identity); ok {
		stop()
		t.Fatal("accepted a new turn above the new deployment concurrency limit")
	}
	if _, err := service.Conversations.Submit(ctx, "one", second.ID, input); err != nil {
		t.Fatalf("submission below the raised concurrency limit: %v", err)
	}
	queued = agenttest.NextJob(t, service, second.ID)
	service.Scheduler.Release(current.Identity, stopFirst)
	service.Scheduler.Release(other.Identity, stopOther)
	if _, stop, ok := service.Scheduler.Acquire(ctx, queued.Identity); ok {
		service.Scheduler.Release(queued.Identity, stop)
	} else {
		t.Fatal("new turn was blocked after the running turns released their slots")
	}
}
