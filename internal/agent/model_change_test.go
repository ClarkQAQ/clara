package agent

import (
	"encoding/json"
	"testing"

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
