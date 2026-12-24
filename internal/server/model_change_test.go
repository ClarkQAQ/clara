package server

import (
	"context"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/agent"
	"clara/internal/relay"
	v1 "clara/internal/rpc/cloud/v1"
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
		chat, err := app.Agents.Create(ctx, "one", "Model changes", false)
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
		page := func(before int64) *v1.GetTimelineResponse {
			t.Helper()
			result, err := client.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
			if err != nil {
				t.Fatal(err)
			}
			return result.Msg
		}
		update("first", "", "")
		update("first", "", "ultra")
		empty := page(0)
		if len(empty.Messages) != 0 || len(empty.Process) != 1 || empty.Process[0].GetModelChange().GetCurrent().GetRuntimeMode() != "ultra" {
			t.Fatalf("wrong initial markers: %v", empty)
		}
		seedUserMessages(t, ctx, db.Message, chat.ID, "early-", "Before", 1, 0)
		update("first", "max", "")
		update("first", "max", "")
		if _, err := app.Agents.SetPresentation(ctx, "one", chat.ID, agent.Presentation{Effort: new("invalid")}); err == nil {
			t.Fatal("invalid effort was accepted")
		}
		seedUserMessages(t, ctx, db.Message, chat.ID, "recent-", "After", timelinePageSize, 1)
		update("second", "", "")
		update("second", "", "persistent")
		latest := page(0)
		if len(latest.Messages) != timelinePageSize || !latest.HasOlder || len(latest.Process) != 2 {
			t.Fatalf("unexpected newest page: %v", latest)
		}
		older := page(latest.Messages[0].Sequence)
		if len(older.Messages) != 1 || len(older.Process) != 2 || older.HasOlder {
			t.Fatalf("unexpected older page: %v", older)
		}
		effort := older.Process[1].ModelChange
		if effort.GetPrevious().GetRuntimeMode() != "ultra" || effort.GetCurrent().GetEffort() != "max" ||
			effort.AfterMessageSequence != older.Messages[0].Sequence || effort.CreatedAt == 0 {
			t.Fatalf("misplaced effort change: %v", effort)
		}
		change := latest.Process[0].ModelChange
		if change.GetPrevious().GetAlias() != "first" || change.GetCurrent().GetAlias() != "second" ||
			change.AfterMessageSequence != latest.Messages[timelinePageSize-1].Sequence || latest.Process[1].GetModelChange().GetCurrent().GetRuntimeMode() != "persistent" {
			t.Fatalf("model changes out of order: %v", latest.Process)
		}
		cursor := empty.Cursor
		var streamed []*v1.Event
		if err := app.drainTimelineEvents(ctx, "one", chat.ID, &cursor, func(e *v1.Event) error {
			streamed = append(streamed, e)
			return nil
		}); err != nil || cursor != latest.Cursor || len(streamed) != 3 {
			t.Fatalf("streamed changes: %v, %v", streamed, err)
		}
		for i, event := range []*v1.Event{older.Process[1], latest.Process[0], latest.Process[1]} {
			if event.Kind != agent.ModelSelectionChanged || event.TurnId != "" || !proto.Equal(event, streamed[i]) {
				t.Fatalf("snapshot %v differs from streamed marker %v", event, streamed[i])
			}
		}
		branch, err := app.Agents.Branch(ctx, "one", chat.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		chat = branch
		update("first", "", "persistent")
		tip := page(0)
		if len(tip.Process) != 3 || !tip.Process[0].GetModelChange().GetInherited() || !tip.Process[1].GetModelChange().GetInherited() ||
			tip.Process[2].GetModelChange().GetInherited() || tip.Process[0].ModelChange.AfterMessageSequence != branch.BranchAfterMessageSequence {
			t.Fatalf("invalid branch boundary: %v", tip.Process)
		}
		prefix := page(tip.Messages[0].Sequence)
		if len(prefix.Process) != 2 || prefix.Process[0].GetModelChange().GetAfterMessageSequence() != 0 ||
			prefix.Process[1].GetModelChange().GetAfterMessageSequence() != prefix.Messages[0].Sequence {
			t.Fatalf("inherited changes have the wrong positions: %v", prefix.Process)
		}
	})
}
