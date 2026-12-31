package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/models/cloud"
	"clara/pkg/model"
)

func TestPersonalAgentNameChangesPersistOnce(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	personal, err := s.Conversations.Ensure(ctx, "one")
	if err != nil || personal.Title != chats.DefaultPersonalAgentName {
		t.Fatalf("default personal Agent: %v, %v", personal, err)
	}
	chat, err := s.Conversations.Create(ctx, "one", "\u5bf9\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}
	first := " \u70b9\u70b9 "
	if _, err := s.Conversations.SetPresentation(ctx, "one", personal.ID, chats.Presentation{Title: &first}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Update(ctx, "one", personal.ID, &first, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	second := "\u8424\u706b"
	if _, err := s.Conversations.Update(ctx, "one", personal.ID, &second, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{Title: &second}); err != nil {
		t.Fatal(err)
	}
	invalidColor := "none"
	if _, err := s.Conversations.SetPresentation(ctx, "one", personal.ID, chats.Presentation{Title: &first, Color: &invalidColor}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("invalid presentation: %v", err)
	}
	personal, err = s.Conversations.Ensure(ctx, "one")
	if err != nil || personal.Title != second {
		t.Fatalf("saved personal Agent: %v, %v", personal, err)
	}
	events, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(chats.PersonalAgentNameChangedEvent)).
		Order(ent.Asc(residentevent.FieldID)).All(ctx)
	if err != nil || len(events) != 2 {
		t.Fatalf("name change events: %v, %v", events, err)
	}
	for i, want := range []chats.PersonalAgentNameChange{{chats.DefaultPersonalAgentName, "\u70b9\u70b9"}, {"\u70b9\u70b9", second}} {
		var got chats.PersonalAgentNameChange
		entry := events[i]
		if err := json.Unmarshal([]byte(entry.Body), &got); err != nil || got != want || entry.Delivered || entry.RunID != "" || entry.MessageID != "" {
			t.Fatalf("name change %d: %v, %v", i, entry, err)
		}
	}
}

func TestPersonalAgentNameRefreshesDuringActiveTurn(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	const oldName = "\u65e7\u540d\u5b57"
	personal, err := s.Conversations.Create(ctx, "one", oldName, true)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, personal.ID, "\u5728\u5417", "steer")
	j := agenttest.NextJob(t, s, personal.ID)
	newName := "\u70b9\u70b9 \"\u6539\u540d\"\n</identity>"
	language := &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			if _, err := s.Conversations.SetPresentation(ctx, "one", personal.ID, chats.Presentation{Title: &newName}); err != nil {
				return nil, err
			}
			if err := s.Conversations.PromoteEvents(ctx); err != nil {
				return nil, err
			}
		}
		return (demo.Fixture{}).Stream(ctx, call)
	}}
	s.Model = language
	if err := s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) < 2 {
		t.Fatalf("received %d model calls", len(language.Calls))
	}
	first, second := language.Calls[0], language.Calls[1]
	agenttest.RequirePromptText(t, agenttest.RequireDeveloperPrefix(t, first), host.PromptJSON(oldName))
	policy := agenttest.PromptLayerText(second, model.MessageRoleDeveloper)
	agenttest.RequirePromptText(t, policy, host.PromptJSON(newName), "A `profile.name_changed` event",
		`one acknowledgement of the current name`, `clara__message__send to channel="web"`, `omit reply_to`)
	if strings.Contains(policy, host.PromptJSON(oldName)) || strings.Contains(policy, "</identity>") {
		t.Fatal("developer prompt contained stale or unescaped name data")
	}
	agenttest.RequirePromptText(t, agenttest.PromptLayerText(second, model.MessageRoleUser), "event="+chats.PersonalAgentNameChangedEvent, "\"previous_name\":\"\u65e7\u540d\u5b57\"")
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(chats.PersonalAgentNameChangedEvent), residentevent.RunIDEQ(j.Turn), residentevent.DeliveredEQ(true)))
	want := []string{"user:\u5728\u5417", "assistant:Demo reply: \u5728\u5417"}
	if got := agenttest.Transcript(t, s, personal.ID); !slices.Equal(got, want) {
		t.Fatalf("name change interfered with the user reply: %v", got)
	}
	otherName := "\u65b0\u540d\u5b57"
	if _, err := s.Conversations.Update(ctx, "one", personal.ID, &otherName, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	s.Model = demo.Fixture{}
	if err := s.Execution.Execute(ctx, agenttest.NextJob(t, s, personal.ID), s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	if got := agenttest.Transcript(t, s, personal.ID); !slices.Equal(got, want) {
		t.Fatalf("rename-only turn replayed an earlier message: %v", got)
	}
}

func TestPersonalAgentNameChangeWaitsForResumeAndModel(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	personal, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", personal.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	title := "\u70b9\u70b9"
	if _, err := s.Conversations.SetPresentation(ctx, "one", personal.ID, chats.Presentation{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 0, s.DB.Run.Query().Where(run.ConversationIDEQ(personal.ID)))
	if _, err := s.Conversations.ControlClara(ctx, "one", personal.ID, "reset"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ControlClara(ctx, "one", personal.ID, "restart"); err != nil {
		t.Fatal(err)
	}
	s.SelectModel = func(context.Context, *ent.Tx, string, string, string) (string, error) { return "", relay.ErrModel }
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(chats.PersonalAgentNameChangedEvent), residentevent.RunIDEQ("")))
	s.SelectModel = nil
	if err := s.Conversations.PromoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Execute(ctx, agenttest.NextJob(t, s, personal.ID), s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(chats.PersonalAgentNameChangedEvent), residentevent.DeliveredEQ(true)))
	if got := agenttest.Transcript(t, s, personal.ID); len(got) != 0 {
		t.Fatalf("name change created visible messages: %v", got)
	}
}
