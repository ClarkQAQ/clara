package server

import (
	"log/slog"
	"testing"

	"clara/internal/agent"
	"clara/internal/auth"
	"clara/internal/db/ent/submission"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"

	"connectrpc.com/connect"
)

func TestTimelineEditRetryRejectsLaterQueuedMessage(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
		accounts := auth.Service{DB: database}
		owner := seedServerAccount(t, ctx, database, "edit-retry@example.test", false)
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
		chat, err := agents.Create(ctx, owner.ID, "Edit retry", false)
		if err != nil {
			t.Fatal(err)
		}
		const instruction = "使用技能「Review」（/mnt/skill-packs/Writing/review/SKILL.md）。"
		draft := "Original input"
		input := &v1.SendMessageRequest{Id: chat.ID, Text: instruction + "\n\n" + draft, Draft: &draft, RequestId: "original-input",
			Skills: []*v1.ComposerSkill{{Name: "Review", Path: "/mnt/skill-packs/Writing/review/SKILL.md"}}}
		first, err := app.SendMessage(ctx, preferenceRequest(input, token))
		if err != nil || first.Msg.TurnId == "" {
			t.Fatalf("send initial input: %v, %v", first, err)
		}
		turnID, messageID := first.Msg.TurnId, first.Msg.MessageId
		if _, err := app.StopTurn(ctx, preferenceRequest(&v1.StopTurnRequest{Id: chat.ID, TurnId: turnID}, token)); err != nil {
			t.Fatal(err)
		}
		snapshot := func(before int64) *v1.GetTimelineResponse {
			t.Helper()
			value, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID, Before: before}, token))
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
		if len(older.Messages) != 1 || older.RetryTurnId != "" || older.EditableInput != nil || len(older.Turns) != 1 || older.Turns[0].ContinueSequence != 0 {
			t.Fatalf("historical page offered a recovery action: %v", older)
		}
		second, err := app.SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: chat.ID, Text: "Later input", Mode: "queue"}, token))
		if err != nil || second.Msg.GetStatus() != "queued" {
			t.Fatalf("queue independent input: %v, %v", second, err)
		}
		latest = snapshot(0)
		if latest.RetryTurnId != "" || latest.RetryMessageId != "" || latest.EditableInput != nil {
			t.Fatalf("later queue item left a recovery action visible: %v", latest)
		}
		edit := &v1.RegenerateReplyRequest{Id: chat.ID, Target: &v1.RegenerateReplyRequest_TurnId{TurnId: turnID},
			Edit: &v1.TurnInputEdit{MessageId: messageID, Text: "Edited input"}}
		if _, err := app.RegenerateReply(ctx, preferenceRequest(edit, token)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("editing with an outdated snapshot: %v", err)
		}
		if _, err := app.UpdateMessageQueue(ctx, preferenceRequest(&v1.UpdateMessageQueueRequest{Id: chat.ID, Action: "remove",
			MessageId: second.Msg.MessageId, Version: latest.Queue.Version}, token)); err != nil {
			t.Fatal(err)
		}
		if updated := snapshot(0); updated.GetEditableInput().GetMessageId() != messageID {
			t.Fatalf("removing the later queue item did not restore recovery: %v", updated)
		}
		replacement, err := app.RegenerateReply(ctx, preferenceRequest(edit, token))
		if err != nil || replacement.Msg.TurnId == "" || replacement.Msg.TurnId == turnID {
			t.Fatalf("edit and retry: %v, %v", replacement, err)
		}
		latest = snapshot(0)
		if len(latest.Messages) != 1 || latest.Messages[0].Id != messageID || latest.Messages[0].TurnId != replacement.Msg.TurnId {
			t.Fatalf("editing changed the input's identity: %v", latest)
		}
		item, err := database.Submission.Query().Where(submission.KeyEQ(messageID)).Only(ctx)
		if err != nil || item.Body != instruction+"\n\nEdited input" || item.Draft != "Edited input" || string(item.Skills) == "[]" {
			t.Fatalf("edited submission lost its text or skill: %v, %v", item, err)
		}
	})
}
