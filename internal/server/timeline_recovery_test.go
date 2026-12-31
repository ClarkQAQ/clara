package server

import (
	"log/slog"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	chats "clara/internal/selected/chat/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

func TestTimelineUserStopAfterContinue(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, database, "stop@example.test", false)
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: auth.Service{DB: database}, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Create(ctx, owner.ID, "Stop and continue", false)
		if err != nil {
			t.Fatal(err)
		}
		for i, turn := range []string{"system-stop", "user-stop"} {
			state := run.StateStopped
			if turn == "user-stop" {
				state = run.StateInterrupted
			}
			if err := testRun(database.Run, chat, turn, state, 10, int64(i+1)).SetFinishedAt(30).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := database.Message.Create().SetKey(turn).SetConversationID(chat.ID).SetTurnID(turn).
				SetRole("user").SetBody("input").SetCreatedAt(10).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			event := func(kind, body string) *ent.EventCreate {
				return database.Event.Create().SetConversationID(chat.ID).SetTurnID(turn).SetKind(kind).SetBody(body).SetCreatedAt(20)
			}
			if err := database.Event.CreateBulk(event("state", "running").SetCreatedAt(10), event(chats.UserStopEvent, ""),
				event("state", "stopped"), event("state", "running")).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		stop, err := database.Event.Create().SetConversationID(chat.ID).SetTurnID("user-stop").
			SetKind(chats.UserStopEvent).SetBody("").SetCreatedAt(20).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		page, err := app.endpoints().ReadTimeline(ctx, owner.ID, &v1.GetTimelineRequest{Id: chat.ID}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Process) != 1 || page.Process[0].Sequence != stop.ID || page.Process[0].Kind != chats.UserStopEvent {
			t.Fatalf("expected only the stop after the latest start: %v", page.Process)
		}
		if len(page.Turns) != 2 || page.Turns[0].StartedAt != 10 || !page.Turns[0].RequiresConfirmation {
			t.Fatalf("lost original timing or interruption details: %v", page.Turns)
		}
	})
}

func TestTimelineEditRetryRejectsLaterQueuedMessage(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		accounts := auth.Service{DB: database}
		owner := seedServerAccount(t, ctx, database, "edit-retry@example.test", false)
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Create(ctx, owner.ID, "Edit retry", false)
		if err != nil {
			t.Fatal(err)
		}
		const instruction = "使用技能「Review」（/mnt/Writing/review/SKILL.md）。"
		draft := "Original input"
		input := &v1.SendMessageRequest{Id: chat.ID, Text: instruction + "\n\n" + draft, Draft: &draft, RequestId: "original-input",
			Skills: []*v1.ComposerSkill{{Name: "Review", Path: "/mnt/Writing/review/SKILL.md"}}}
		first, err := app.endpoints().SendMessage(ctx, preferenceRequest(input, token))
		if err != nil || first.Msg.TurnId == "" {
			t.Fatalf("send initial input: %v, %v", first, err)
		}
		turnID, messageID := first.Msg.TurnId, first.Msg.MessageId
		if _, err := app.endpoints().StopTurn(ctx, preferenceRequest(&v1.StopTurnRequest{Id: chat.ID, TurnId: turnID}, token)); err != nil {
			t.Fatal(err)
		}
		snapshot := func(before int64) *v1.GetTimelineResponse {
			t.Helper()
			value, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
			if err != nil {
				t.Fatal(err)
			}
			return value.Msg
		}
		latest := snapshot(0)
		parts := latest.GetEditableInput().GetComposerContent().GetParts()
		if len(parts) != 2 || parts[0].GetSkill().GetPath() != input.Skills[0].Path || parts[1].GetText() != draft ||
			len(latest.Messages) != 1 || latest.Messages[0].Text != "Review"+draft || latest.Messages[0].ComposerContent == nil {
			t.Fatalf("legacy skill selection was not restored: %v", latest)
		}
		if latest.RetryTurnId != turnID || latest.GetEditableInput().GetMessageId() != messageID || latest.GetEditableInput().GetDraft() != draft ||
			len(latest.Queue.GetMessages()) != 1 || latest.Queue.Messages[0].Id != messageID {
			t.Fatalf("stopped with its original input in the paused queue: %v", latest)
		}
		older := snapshot(latest.Messages[0].Sequence + 1)
		for _, page := range []*v1.GetTimelineResponse{latest, older} {
			if len(page.Process) != 1 || page.Process[0].Kind != chats.UserStopEvent || page.Process[0].TurnId != turnID {
				t.Fatalf("missing stop before the turn started: %v", page.Process)
			}
		}
		if len(older.Messages) != 1 || older.RetryTurnId != "" || older.EditableInput != nil || len(older.Turns) != 1 || older.Turns[0].ContinueSequence != 0 {
			t.Fatalf("historical page offered a recovery action: %v", older)
		}
		second, err := app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: chat.ID, Text: "Later input", Mode: "queue"}, token))
		if err != nil || second.Msg.GetStatus() != "queued" {
			t.Fatalf("queue independent input: %v, %v", second, err)
		}
		latest = snapshot(0)
		if latest.RetryTurnId != "" || latest.RetryMessageId != "" || latest.EditableInput != nil {
			t.Fatalf("later queue item left a recovery action visible: %v", latest)
		}
		edit := &v1.RegenerateReplyRequest{Id: chat.ID, Target: &v1.RegenerateReplyRequest_TurnId{TurnId: turnID},
			Edit: &v1.TurnInputEdit{MessageId: messageID, Text: "Edited input"}}
		if _, err := app.endpoints().RegenerateReply(ctx, preferenceRequest(edit, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("editing with an outdated snapshot: %v", err)
		}
		if _, err := app.endpoints().UpdateMessageQueue(ctx, preferenceRequest(&v1.UpdateMessageQueueRequest{Id: chat.ID, Action: "remove",
			MessageId: second.Msg.MessageId, Version: latest.Queue.Version}, token)); err != nil {
			t.Fatal(err)
		}
		if updated := snapshot(0); updated.GetEditableInput().GetMessageId() != messageID {
			t.Fatalf("removing the later queue item did not restore recovery: %v", updated)
		}
		replacement, err := app.endpoints().RegenerateReply(ctx, preferenceRequest(edit, token))
		if err != nil || replacement.Msg.TurnId == "" || replacement.Msg.TurnId == turnID {
			t.Fatalf("edit and retry: %v, %v", replacement, err)
		}
		latest = snapshot(0)
		if len(latest.Process) != 0 {
			t.Fatalf("replacement inherited stop events: %v", latest.Process)
		}
		if len(latest.Messages) != 1 || latest.Messages[0].Id != messageID || latest.Messages[0].TurnId != replacement.Msg.TurnId {
			t.Fatalf("editing changed the input's identity: %v", latest)
		}
		item, err := database.Submission.Query().Where(submission.KeyEQ(messageID)).Only(ctx)
		if err != nil || item.Body != instruction+"\n\nEdited input" || item.Draft != "Edited input" || string(item.Skills) == "[]" {
			t.Fatalf("edited submission lost its text or skill: %v, %v", item, err)
		}
	})
}
