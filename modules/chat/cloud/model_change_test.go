package conversation_test

import (
	"encoding/json"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
)

func TestSubmittedModelChange(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "Selection", false)
	if err != nil {
		t.Fatal(err)
	}
	first := composer.ModelSelection{Alias: "a", RuntimeMode: "swarm"}
	second := composer.ModelSelection{Alias: "b", Effort: "max"}
	submit := func(text string, selection composer.ModelSelection) {
		t.Helper()
		if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: text, RequestID: text, Mode: "steer", Selection: &selection}); err != nil {
			t.Fatal(err)
		}
	}
	submit("first", first)
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	last, err := chatlog.LatestMessageSequence(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	submit("second", second)
	submit("second", second)
	row, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(chats.ModelSelectionChanged)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var change chats.ModelChange
	if json.Unmarshal([]byte(row.Body), &change) != nil || change.Previous != first || change.Current != second || row.AfterMessageSequence != last {
		t.Fatalf("unexpected change: %+v", row)
	}
	if got := agenttest.Transcript(t, s, chat.ID); len(got) != 3 || got[2] != "user:second" {
		t.Fatalf("unexpected messages: %v", got)
	}
}

func TestModelChangeFollowsQueuedInputAndBranch(t *testing.T) {
	s, ctx := agenttest.New(t), t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "Selection", false)
	if err != nil {
		t.Fatal(err)
	}
	submit := func(text, alias, mode string) chats.SubmissionResult {
		t.Helper()
		value, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: text, RequestID: text, Mode: mode,
			Selection: &composer.ModelSelection{Alias: alias}})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	changes := func() []*ent.Event {
		t.Helper()
		rows, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(chats.ModelSelectionChanged)).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	first := submit("one", "a", "steer")
	cancelled := submit("withdraw", "b", "queue")
	if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, cancelled.MessageID, "withdraw", agenttest.QueueTest(t, s, chat.ID).Version); err != nil {
		t.Fatal(err)
	}
	submit("two", "c", "queue")
	if _, err := s.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{ModelAlias: new("d")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(changes()) != 0 {
		t.Fatal("a pending input or a picker change created a divider")
	}
	position, err := chatlog.LatestMessageSequence(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	rows := changes()
	var change chats.ModelChange
	if len(rows) != 1 || rows[0].AfterMessageSequence != position || json.Unmarshal([]byte(rows[0].Body), &change) != nil ||
		change.Previous.Alias != "a" || change.Current.Alias != "c" {
		t.Fatalf("queued change: %+v", rows)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	source := chat.ID
	chat, err = s.Conversations.Branch(ctx, "one", source, "", "")
	if err != nil {
		t.Fatal(err)
	}
	submit("same", "c", "steer")
	if rows := changes(); len(rows) != 1 || json.Unmarshal([]byte(rows[0].Body), &change) != nil || !change.Inherited {
		t.Fatalf("branch repeated its last selection: %v", rows)
	}
	chat, err = s.Conversations.Branch(ctx, "one", source, "", chatlog.AnswerMessageKey(first.TurnID))
	if err != nil {
		t.Fatal(err)
	}
	submit("replacement", "d", "steer")
	rows = changes()
	change = chats.ModelChange{}
	if len(rows) != 1 || rows[0].AfterMessageSequence != chat.BranchAfterMessageSequence ||
		json.Unmarshal([]byte(rows[0].Body), &change) != nil || change.Inherited || change.Previous.Alias != "a" || change.Current.Alias != "d" {
		t.Fatalf("wrong selection after branching from the first reply: %+v", rows)
	}
}
