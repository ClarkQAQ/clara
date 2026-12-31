package conversation_test

import (
	"context"
	"errors"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationcreaterequest"
	"clara/ent/cloud/event"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	chats "clara/internal/selected/chat/cloud"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/internal/selected/chat/cloud/suggestions"
	"clara/internal/selected/chat/cloud/workspace"
	"clara/internal/selected/settings/cloud"
)

func TestTemporaryConversationMemoryIsolation(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	temporary, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []*ent.Conversation{temporary, ordinary} {
		agenttest.SubmitTest(t, s, item.ID, item.ID, "steer")
	}
	for _, item := range []*ent.Conversation{temporary, ordinary} {
		page, err := s.Search.Recall(ctx, "one", item.ID, chatsearch.MessageSearch{Scope: "all"})
		if err != nil || len(page.Messages) != 1 || page.Messages[0].Owner != item.ID {
			t.Fatalf("recall from %s: %+v %v", item.ID, page, err)
		}
	}
	if err := workspace.RequireSharedMemory(ctx, s.DB.Client, "one", temporary.ID); !ent.IsNotFound(err) {
		t.Fatalf("Clara can manage temporary conversation: %v", err)
	}
	if _, err := s.Conversations.Branch(ctx, "one", temporary.ID, "", ""); !errors.Is(err, chats.ErrTemporaryConversation) {
		t.Fatalf("branch: %v", err)
	}
}

func TestTemporaryConversationDiscardAndPrune(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	create := func(request string) *ent.Conversation {
		t.Helper()
		value, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "temporary draft title", request)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	active := func(conversation string) context.Context {
		t.Helper()
		j := agenttest.NextJob(t, s, conversation)
		run, cancel, ok := s.Scheduler.Acquire(ctx, j.Identity)
		if !ok {
			t.Fatal("could not acquire test turn")
		}
		t.Cleanup(func() { s.Scheduler.Release(j.Identity, cancel) })
		return run
	}
	assertRemoved := func(item *ent.Conversation, run context.Context) {
		t.Helper()
		if !errors.Is(run.Err(), context.Canceled) {
			t.Fatal("turn was not canceled")
		}
		if _, err := s.Conversations.Get(ctx, "one", item.ID); !ent.IsNotFound(err) {
			t.Fatalf("temporary still present: %v", err)
		}
		if _, err := runevents.ActiveRunID(ctx, s.DB.Client, item.ID); !ent.IsNotFound(err) {
			t.Fatalf("active run still present: %v", err)
		}
		if got := agenttest.Transcript(t, s, item.ID); len(got) != 0 {
			t.Fatalf("temporary transcript still present: %v", got)
		}
	}
	seedDelivery := func(turn string, sequence int64) {
		t.Helper()
		if err := s.DB.ChannelDelivery.Create().SetID(turn).SetTurnID(turn).SetBindingID("fixture").
			SetCredential([]byte{1}).SetBody("fixture").SetReplyKey("").SetSequence(sequence).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	discarded := create("discarded")
	discardedInput := agenttest.SubmitTest(t, s, discarded.ID, "discard me", "steer")
	seedDelivery(discardedInput.TurnID, 1)
	discardedRun := active(discarded.ID)
	for range 2 {
		if err := s.Conversations.DiscardTemporaryConversation(ctx, "one", discarded.ID); err != nil {
			t.Fatal(err)
		}
	}
	assertRemoved(discarded, discardedRun)
	agenttest.CountTest(t, 0, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(discardedInput.TurnID)))
	if _, err := s.Conversations.SaveTemporaryConversation(ctx, "one", discarded.ID); !ent.IsNotFound(err) {
		t.Fatalf("late save: %v", err)
	}
	if _, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "temporary draft title", "discarded"); !ent.IsNotFound(err) {
		t.Fatalf("late create replay: %v", err)
	}
	record, err := s.DB.ConversationCreateRequest.Query().Where(conversationcreaterequest.AccountIDEQ("one"),
		conversationcreaterequest.RequestIDEQ("discarded")).Only(ctx)
	if err != nil || record.Title != "" {
		t.Fatalf("temporary create title still present: %+v %v", record, err)
	}

	stale := create("stale")
	recent := create("recent")
	saved := create("saved")
	if _, err := s.Conversations.SaveTemporaryConversation(ctx, "one", saved.ID); err != nil {
		t.Fatal(err)
	}
	staleInput := agenttest.SubmitTest(t, s, stale.ID, "expired", "steer")
	seedDelivery(staleInput.TurnID, 2)
	recentInput := agenttest.SubmitTest(t, s, recent.ID, "retain", "steer")
	seedDelivery(recentInput.TurnID, 3)
	staleRun := active(stale.ID)
	expired := host.Now() - (25 * time.Hour).Milliseconds()
	if err := s.DB.Conversation.Update().Where(conversation.IDIn(stale.ID, recent.ID, saved.ID)).SetUpdatedAt(expired).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Event.Update().Where(event.ConversationIDEQ(stale.ID)).SetCreatedAt(expired).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Events.Emit(ctx, stale.ID, "", suggestions.PromptSuggestionEvent, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Events.Emit(ctx, recent.ID, "", "state", "recent activity"); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PruneTemporaryConversations(ctx); err != nil {
		t.Fatal(err)
	}
	assertRemoved(stale, staleRun)
	agenttest.CountTest(t, 0, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(staleInput.TurnID)))
	agenttest.CountTest(t, 1, s.DB.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(recentInput.TurnID)))
	for _, item := range []*ent.Conversation{recent, saved} {
		if _, err := s.Conversations.Get(ctx, "one", item.ID); err != nil {
			t.Fatalf("unexpectedly pruned %s: %v", item.ID, err)
		}
	}
}

func TestTemporaryConversationAppliesUpdatedIdlePeriod(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	settings, err := runtimesettings.Open(ctx, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	s.Blobs.UseRuntimeSettings(settings)
	chat, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "idle", "")
	if err != nil {
		t.Fatal(err)
	}
	earlier := host.Now() - (2 * time.Hour).Milliseconds()
	if err := s.DB.Conversation.UpdateOneID(chat.ID).SetUpdatedAt(earlier).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Event.Update().Where(event.ConversationIDEQ(chat.ID)).SetCreatedAt(earlier).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, ttl := range []time.Duration{3 * time.Hour, time.Hour} {
		_, err := settings.Update(ctx, audit.Actor{Identity: "one"}, settings.Current().Revision, func(v *runtimesettings.Values) error {
			v.Overrides.TemporaryTTL = ttl
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Conversations.PruneTemporaryConversations(ctx); err != nil {
			t.Fatal(err)
		}
		found, err := s.DB.Conversation.Query().Where(conversation.IDEQ(chat.ID)).Exist(ctx)
		if err != nil || found != (ttl > 2*time.Hour) {
			t.Fatalf("after updating %v: present=%v, %v", ttl, found, err)
		}
	}
}
