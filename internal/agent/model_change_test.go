package agent

import (
	"encoding/json"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
)

func TestSubmittedModelChange(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Create(ctx, "one", "Selection", false)
	if err != nil {
		t.Fatal(err)
	}
	first := ModelSelection{Alias: "a", RuntimeMode: "ultra"}
	second := ModelSelection{Alias: "b", Effort: "max"}
	submit := func(text string, selection ModelSelection) {
		t.Helper()
		if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: text, RequestID: text, Mode: "steer", Selection: &selection}); err != nil {
			t.Fatal(err)
		}
	}
	submit("first", first)
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	last, err := latestMessageSequence(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	submit("second", second)
	submit("second", second)
	row, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(ModelSelectionChanged)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var change ModelChange
	if json.Unmarshal([]byte(row.Body), &change) != nil || change.Previous != first || change.Current != second || row.AfterMessageSequence != last {
		t.Fatalf("unexpected change: %+v", row)
	}
	if got := transcript(t, s, chat.ID); len(got) != 3 || got[2] != "user:second" {
		t.Fatalf("unexpected messages: %v", got)
	}
}

func TestModelChangeFollowsQueuedInputAndBranch(t *testing.T) {
	s, ctx := testService(t), t.Context()
	chat, err := s.Create(ctx, "one", "Selection", false)
	if err != nil {
		t.Fatal(err)
	}
	submit := func(text, alias, mode string) SubmissionResult {
		t.Helper()
		value, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: text, RequestID: text, Mode: mode,
			Selection: &ModelSelection{Alias: alias}})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	changes := func() []*ent.Event {
		t.Helper()
		rows, err := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ(ModelSelectionChanged)).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	first := submit("one", "a", "steer")
	cancelled := submit("withdraw", "b", "queue")
	if _, err := s.ChangeQueue(ctx, "one", chat.ID, cancelled.MessageID, "withdraw", queueTest(t, s, chat.ID).Version); err != nil {
		t.Fatal(err)
	}
	submit("two", "c", "queue")
	if _, err := s.SetPresentation(ctx, "one", chat.ID, Presentation{ModelAlias: new("d")}); err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(changes()) != 0 {
		t.Fatal("a pending input or a picker change created a divider")
	}
	position, err := latestMessageSequence(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.promoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	rows := changes()
	var change ModelChange
	if len(rows) != 1 || rows[0].AfterMessageSequence != position || json.Unmarshal([]byte(rows[0].Body), &change) != nil ||
		change.Previous.Alias != "a" || change.Current.Alias != "c" {
		t.Fatalf("queued change: %+v", rows)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	source := chat.ID
	chat, err = s.Branch(ctx, "one", source, "", "")
	if err != nil {
		t.Fatal(err)
	}
	submit("same", "c", "steer")
	if rows := changes(); len(rows) != 1 || json.Unmarshal([]byte(rows[0].Body), &change) != nil || !change.Inherited {
		t.Fatalf("branch repeated its last selection: %v", rows)
	}
	chat, err = s.Branch(ctx, "one", source, "", answerMessageKey(first.TurnID))
	if err != nil {
		t.Fatal(err)
	}
	submit("replacement", "d", "steer")
	rows = changes()
	change = ModelChange{}
	if len(rows) != 1 || rows[0].AfterMessageSequence != chat.BranchAfterMessageSequence ||
		json.Unmarshal([]byte(rows[0].Body), &change) != nil || change.Inherited || change.Previous.Alias != "a" || change.Current.Alias != "d" {
		t.Fatalf("wrong selection after branching from the first reply: %+v", rows)
	}
}
