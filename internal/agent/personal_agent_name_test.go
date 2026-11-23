package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"clara-cloud/ent"
	"clara-cloud/ent/residentevent"
	"clara-cloud/ent/run"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
)

func TestPersonalAgentNameChangesPersistOnce(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	personal, err := s.Clara.Ensure(ctx, "one")
	if err != nil || personal.Title != DefaultPersonalAgentName {
		t.Fatalf("default personal Agent: %v, %v", personal, err)
	}
	chat, err := s.Create(ctx, "one", "对话", false)
	if err != nil {
		t.Fatal(err)
	}
	first := " 点点 "
	if _, err := s.SetPresentation(ctx, "one", personal.ID, Presentation{Title: &first}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "one", personal.ID, &first, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	second := "萤火"
	if _, err := s.Update(ctx, "one", personal.ID, &second, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPresentation(ctx, "one", chat.ID, Presentation{Title: &second}); err != nil {
		t.Fatal(err)
	}
	invalidColor := "none"
	if _, err := s.SetPresentation(ctx, "one", personal.ID, Presentation{Title: &first, Color: &invalidColor}); err != ErrInvalid {
		t.Fatalf("invalid presentation: %v", err)
	}
	personal, err = s.Clara.Ensure(ctx, "one")
	if err != nil || personal.Title != second {
		t.Fatalf("saved personal Agent: %v, %v", personal, err)
	}
	events, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(personalAgentNameChangedEvent)).
		Order(ent.Asc(residentevent.FieldID)).All(ctx)
	if err != nil || len(events) != 2 {
		t.Fatalf("name change events: %v, %v", events, err)
	}
	for i, want := range []personalAgentNameChange{{DefaultPersonalAgentName, "点点"}, {"点点", second}} {
		var got personalAgentNameChange
		entry := events[i]
		if err := json.Unmarshal([]byte(entry.Body), &got); err != nil || got != want || entry.Delivered || entry.RunID != "" || entry.MessageID != "" {
			t.Fatalf("name change %d: %v, %v", i, entry, err)
		}
	}
}

func TestPersonalAgentNameRefreshesDuringActiveTurn(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	const oldName = "旧名字"
	personal, err := s.Create(ctx, "one", oldName, true)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, personal.ID, "在吗", "steer")
	j := nextJob(t, s, personal.ID)
	newName := "点点 \"改名\"\n</identity>"
	language := &capturedPromptModel{reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			if _, err := s.SetPresentation(ctx, "one", personal.ID, Presentation{Title: &newName}); err != nil {
				return nil, err
			}
			if err := s.Clara.promoteEvents(ctx); err != nil {
				return nil, err
			}
		}
		return (Demo{}).Stream(ctx, call)
	}}
	s.Model = language
	if err := s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) < 2 {
		t.Fatalf("received %d model calls", len(language.calls))
	}
	first, second := language.calls[0], language.calls[1]
	requirePromptText(t, requireDeveloperPrefix(t, first), promptJSON(oldName))
	policy := requireDeveloperPrefix(t, second)
	requirePromptText(t, policy, promptJSON(newName), "A `profile.name_changed` event",
		`You may briefly and naturally acknowledge the change`, `message_send to channel="web"`, `omit reply_to`)
	if strings.Contains(policy, promptJSON(oldName)) || strings.Contains(policy, "</identity>") {
		t.Fatal("developer prompt contained stale or unescaped name data")
	}
	requirePromptText(t, promptLayerText(second, model.MessageRoleUser), "event="+personalAgentNameChangedEvent, `"previous_name":"旧名字"`)
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(personalAgentNameChangedEvent), residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(true)))
	want := []string{"user:在吗", "assistant:演示回复：在吗"}
	if got := transcript(t, s, personal.ID); !slices.Equal(got, want) {
		t.Fatalf("name change interfered with the user reply: %v", got)
	}
	otherName := "新名字"
	if _, err := s.Update(ctx, "one", personal.ID, &otherName, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	s.Model = Demo{}
	if err := s.execute(ctx, nextJob(t, s, personal.ID), s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	if got := transcript(t, s, personal.ID); !slices.Equal(got, want) {
		t.Fatalf("rename-only turn replayed an earlier message: %v", got)
	}
}

func TestPersonalAgentNameChangeWaitsForResumeAndModel(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	personal, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlClara(ctx, "one", personal.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	title := "点点"
	if _, err := s.SetPresentation(ctx, "one", personal.ID, Presentation{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, 0, s.DB.Run.Query().Where(run.ConversationIDEQ(personal.ID)))
	if _, err := s.ControlClara(ctx, "one", personal.ID, "reset"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControlClara(ctx, "one", personal.ID, "restart"); err != nil {
		t.Fatal(err)
	}
	s.SelectModel = func(context.Context, *ent.Tx, string, string) (string, error) { return "", relay.ErrModel }
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(personalAgentNameChangedEvent), residentevent.RunIDEQ("")))
	s.SelectModel = nil
	if err := s.Clara.promoteEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.execute(ctx, nextJob(t, s, personal.ID), s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ(personalAgentNameChangedEvent), residentevent.DeliveredEQ(true)))
	if got := transcript(t, s, personal.ID); len(got) != 0 {
		t.Fatalf("name change created visible messages: %v", got)
	}
}
