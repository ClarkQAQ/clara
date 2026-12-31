package messaging_test

import (
	"encoding/json"
	"testing"

	"clara/ent/cloud/claramessagereaction"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/channels/agent"
	"clara/internal/selected/chat/cloud/checkpoint"
	chatlog "clara/internal/selected/chat/cloud/history"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
)

func TestClaraReactionToolSetsOwnReactionAndRecoversItsReceipt(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	c, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	input := agenttest.SubmitTest(t, s, c.ID, "react here", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	reaction := s.Messages.ReactionTool(j)
	reference := input.MessageID
	call := func(id, value string, wantError, wantChanged bool) {
		t.Helper()
		ctx, changed := store.TrackCommittedChanges(ctx)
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
	if _, err := s.Execution.Begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	userReaction := make(chan error, 1)
	go func() {
		_, err := s.Messages.React(ctx, "one", c.ID, input.MessageID, "😂")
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
	reference = chatlog.MessageReference(row)
	call("set", "👍", false, false)
	call("set", "👎", true, false)
	call("same", "👍", false, false)
	reactionState := s.DB.ClaraMessageReaction.Query().Where(claramessagereaction.HasMessageWith(message.KeyEQ(input.MessageID)))
	state, err := reactionState.Clone().Only(ctx)
	if err != nil || state.UserEmoji != "😂" || state.ClaraEmoji != "👍" {
		t.Fatalf("both reactions: %+v %v", state, err)
	}
	agenttest.CountTest(t, 2, s.DB.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ("message.reaction")))
	call("clear", "", false, true)
	call("set", "👍", false, false)
	state, err = reactionState.Clone().Only(ctx)
	if err != nil || state.UserEmoji != "😂" || state.ClaraEmoji != "" {
		t.Fatalf("cleared Clara reaction: %+v %v", state, err)
	}
	agenttest.CountTest(t, 3, s.DB.Event.Query().Where(event.ConversationIDEQ(c.ID), event.KindEQ("message.reaction")))

	lost := &checkpoint.State{Effects: map[string]bool{"set": true, "same": true, "uncommitted": true}, Staged: []model.Message{{
		Role: model.MessageRoleAssistant,
		Content: []model.MessagePart{
			model.ToolCallPart{ToolCallID: "set", ToolName: messaging.MessageReactionTool},
			model.ToolCallPart{ToolCallID: "same", ToolName: messaging.MessageReactionTool},
			model.ToolCallPart{ToolCallID: "uncommitted", ToolName: messaging.MessageReactionTool},
		},
	}}}
	if err := messaging.RecoverDeliveries(ctx, s.DB.Client, j.Turn, lost); err != nil {
		t.Fatal(err)
	}
	want := messaging.MessageReactionReceipt{MessageID: reference, Emoji: "👍"}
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
		var receipt messaging.MessageReactionReceipt
		if err := json.Unmarshal([]byte(output.Text), &receipt); err != nil || receipt != want {
			t.Fatalf("recovered receipt %s = %+v, want %+v: %v", id, receipt, want, err)
		}
	}
	if lost.Effects["uncommitted"] || lost.RecoverPending() {
		t.Fatal("reaction recovery left an uncertain effect")
	}
}
