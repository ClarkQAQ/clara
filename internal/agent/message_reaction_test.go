package agent

import (
	"encoding/json"
	"testing"

	"clara/internal/db/ent/claramessagereaction"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/entstore"
	"clara/pkg/model"
)

func TestClaraReactionToolSetsOwnReactionAndRecoversItsReceipt(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	c, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	input := submitTest(t, s, c.ID, "react here", "steer")
	j := nextJob(t, s, c.ID)
	reaction := s.Clara.reactionTool(j)
	reference := input.MessageID
	call := func(id, value string, wantError, wantChanged bool) {
		t.Helper()
		ctx, changed := entstore.TrackCommittedChanges(ctx)
		params, err := json.Marshal(map[string]string{"message_id": reference, "emoji": value})
		if err != nil {
			t.Fatal(err)
		}
		got, err := reaction.Run(ctx, model.ToolCall{ID: id, Input: string(params)})
		if err != nil || got.IsError != wantError || changed.Load() != wantChanged {
			t.Fatalf("reaction %q: %+v, %v, changed = %v, want %v", value, got, err, changed.Load(), wantChanged)
		}
	}
	call("set", "👍", true, false)
	if _, err := s.begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	userReaction := make(chan error, 1)
	go func() {
		_, err := s.Clara.SetUserMessageReaction(ctx, "one", c.ID, input.MessageID, "😂")
		userReaction <- err
	}()
	call("set", "👍", false, true)
	if err := <-userReaction; err != nil {
		t.Fatal(err)
	}
	row, err := s.DB.Message.Query().Where(message.KeyEQ(input.MessageID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	reference = messageReference(row)
	call("set", "👍", false, false)
	call("set", "👎", true, false)
	call("same", "👍", false, false)
	reactionState := s.DB.ClaraMessageReaction.Query().Where(claramessagereaction.HasMessageWith(message.KeyEQ(input.MessageID)))
	state, err := reactionState.Clone().Only(ctx)
	if err != nil || state.UserEmoji != "😂" || state.ClaraEmoji != "👍" {
		t.Fatalf("both reactions: %+v %v", state, err)
	}
	countTest(t, 2, s.DB.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ("message.reaction")))
	call("clear", "", false, true)
	call("set", "👍", false, false)
	state, err = reactionState.Clone().Only(ctx)
	if err != nil || state.UserEmoji != "😂" || state.ClaraEmoji != "" {
		t.Fatalf("cleared Clara reaction: %+v %v", state, err)
	}
	countTest(t, 3, s.DB.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ("message.reaction")))

	lost := &checkpoint{Effects: map[string]bool{"set": true, "same": true, "uncommitted": true}, Staged: []model.Message{{
		Role: model.MessageRoleAssistant,
		Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: "set", ToolName: messageReactionTool},
			model.ToolCallPart{ToolCallID: "same", ToolName: messageReactionTool},
			model.ToolCallPart{ToolCallID: "uncommitted", ToolName: messageReactionTool},
		},
	}}}
	if err := recoverDeliveries(ctx, s.DB.Client, j.turn, lost); err != nil {
		t.Fatal(err)
	}
	want := messageReactionReceipt{MessageID: reference, Emoji: "👍"}
	for _, id := range []string{"set", "same"} {
		result := lost.Results[id]
		if len(result.Content) != 1 {
			t.Fatalf("recovered receipt %s has %d results", id, len(result.Content))
		}
		part, ok := model.AsMessagePart[model.ToolResultPart](result.Content[0])
		if !ok {
			t.Fatalf("recovered receipt %s has invalid result: %+v", id, result.Content[0])
		}
		output, ok := part.Output.(model.ToolResultOutputContentText)
		if !ok {
			t.Fatalf("recovered receipt %s has output %T", id, part.Output)
		}
		var receipt messageReactionReceipt
		if err := json.Unmarshal([]byte(output.Text), &receipt); err != nil || receipt != want {
			t.Fatalf("recovered receipt %s = %+v, want %+v: %v", id, receipt, want, err)
		}
	}
	if lost.Effects["uncommitted"] || lost.recoverPending() {
		t.Fatal("reaction recovery left an uncertain effect")
	}
}
