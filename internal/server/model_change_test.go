package server

import (
	"context"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	v1 "clara/internal/rpc/cloud/v1"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/api"
	relay "clara/internal/selected/models/cloud"
	store "clara/internal/store/cloud"
	"google.golang.org/protobuf/proto"
)

func TestTimelineModelChanges(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		fixture, client := testConversationStreams(t, db)
		app, token := fixture.app, fixture.token["one"]
		app.Agents.SelectModel = func(_ context.Context, _ *ent.Tx, _, alias, effort string) (string, error) {
			if effort == "invalid" {
				return "", relay.ErrModel
			}
			if alias == "" {
				return "first", nil
			}
			return alias, nil
		}
		chat, err := app.Agents.Conversations.Create(ctx, "one", "Model changes", false)
		if err != nil {
			t.Fatal(err)
		}
		update := func(alias, effort, mode string) {
			t.Helper()
			_, err := client.SetConversationPresentation(ctx, preferenceRequest(&v1.SetConversationPresentationRequest{
				Id: chat.ID, ModelAlias: &alias, ReasoningEffort: &effort, RuntimeMode: &mode,
			}, token))
			if err != nil {
				t.Fatal(err)
			}
		}
		send := func(text string) {
			t.Helper()
			sent, err := client.SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: chat.ID, RequestId: text, Text: text}, token))
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Run.UpdateOneID(sent.Msg.TurnId).SetState(run.StateCompleted).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		page := func(before int64) *v1.GetTimelineResponse {
			t.Helper()
			result, err := client.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
			if err != nil {
				t.Fatal(err)
			}
			return result.Msg
		}
		update("first", "", "swarm")
		send("start")
		initial := page(0)
		// An older session can end with picker changes that the user never sent.
		legacy := func(after int64, body string) {
			t.Helper()
			if err := db.Event.Create().SetConversationID(chat.ID).SetKind(chats.ModelSelectionChanged).
				SetTurnID("").SetAfterMessageSequence(after).SetCreatedAt(1).SetBody(body).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Message.UpdateOneID(initial.Messages[0].Sequence).ClearModelSelection().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		legacy(initial.Messages[0].Sequence, `{"Previous":{"Alias":"first","RuntimeMode":"ultra"},"Current":{"Alias":"second","Effort":"high"}}`)
		if unsent := page(0); len(unsent.Process) != 0 {
			t.Fatalf("unsent legacy change: %v", unsent.Process)
		}
		update("second", "high", "")
		update("first", "", "swarm")
		send("unchanged")
		before := page(0)
		if len(initial.Process) != 0 || len(before.Process) != 0 {
			t.Fatalf("initial or reverted selection was recorded: %v, %v", initial.Process, before.Process)
		}
		legacy(before.Messages[1].Sequence, `{"Previous":{"Alias":"first","RuntimeMode":"ultra"},"Current":{"Alias":"first","Effort":"low"}}`)
		legacy(before.Messages[1].Sequence, `{"Previous":{"Alias":"first","Effort":"low"},"Current":{"Alias":"first","Effort":"medium"}}`)
		before = page(0)
		update("first", "low", "")
		update("first", "max", "")
		if _, err := app.Agents.Conversations.SetPresentation(ctx, "one", chat.ID, chats.Presentation{Effort: new("invalid")}); err == nil {
			t.Fatal("invalid effort was accepted")
		}
		if _, err := app.Agents.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: ""}); err == nil {
			t.Fatal("empty message was accepted")
		}
		if unsent := page(0); unsent.Cursor != before.Cursor || len(unsent.Process) != 0 {
			t.Fatalf("unsent changes reached the timeline: %v", unsent.Process)
		}
		send("max")
		// Put the next change at the start of the newest page.
		update("second", "", "")
		update("second", "low", "")
		update("second", "high", "")
		send("second")
		seedUserMessages(t, ctx, db.Message, chat.ID, "recent-", "After", chatapi.TimelinePageSize-1, 1)
		latest := page(0)
		if len(latest.Messages) != chatapi.TimelinePageSize || !latest.HasOlder || len(latest.Process) != 1 {
			t.Fatalf("unexpected newest page: %v", latest.Process)
		}
		older := page(latest.Messages[0].Sequence)
		if len(older.Messages) != 3 || len(older.Process) != 1 || older.HasOlder {
			t.Fatalf("unexpected older page: %v", older)
		}
		effort := older.Process[0].ModelChange
		if effort.GetPrevious().GetRuntimeMode() != "swarm" || effort.GetCurrent().GetEffort() != "max" ||
			effort.AfterMessageSequence != older.Messages[1].Sequence || effort.CreatedAt == 0 {
			t.Fatalf("misplaced effort change: %v", effort)
		}
		change := latest.Process[0].ModelChange
		if change.GetPrevious().GetAlias() != "first" || change.GetCurrent().GetAlias() != "second" ||
			change.GetPrevious().GetEffort() != "max" || change.GetCurrent().GetEffort() != "high" ||
			change.AfterMessageSequence != older.Messages[2].Sequence {
			t.Fatalf("wrong final selection: %v", change)
		}
		cursor := before.Cursor
		var streamed []*v1.Event
		if err := app.endpoints().DrainTimelineEvents(ctx, "one", chat.ID, &cursor, func(e *v1.Event) error {
			if e.Kind == chats.ModelSelectionChanged {
				streamed = append(streamed, e)
			}
			return nil
		}); err != nil || cursor != latest.Cursor || len(streamed) != 2 {
			t.Fatalf("streamed changes: %v, %v", streamed, err)
		}
		for i, event := range []*v1.Event{older.Process[0], latest.Process[0]} {
			if event.TurnId != "" || !proto.Equal(event, streamed[i]) {
				t.Fatalf("snapshot %v differs from streamed marker %v", event, streamed[i])
			}
		}
	})
}
