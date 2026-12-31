package server

import (
	"encoding/json"
	"log/slog"
	"testing"

	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
)

func TestTimelineOffersCorrectionWithContinuation(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, database, "timeline-correction@example.test", false)
		accounts := auth.Service{DB: database}
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
		chat, err := agents.Conversations.Create(ctx, owner.ID, "Correction", false)
		if err != nil {
			t.Fatal(err)
		}
		const text = "Original text"
		first, err := app.endpoints().SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: chat.ID, Text: text}, token))
		if err != nil {
			t.Fatal(err)
		}
		turnID, messageID := first.Msg.TurnId, first.Msg.MessageId
		if err := database.TurnInput.Update().Where(turninput.TurnIDEQ(turnID)).SetDelivered(true).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := database.Submission.Update().Where(submission.KeyEQ(messageID)).SetStatus(submission.StatusDelivered).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		const version = 7
		if err := database.AgentContext.Update().Where(agentcontext.ConversationIDEQ(chat.ID)).SetVersion(version).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		checkpoint, err := json.Marshal(map[string]any{
			"ContextVersion": version,
			"ToolBoundary":   true,
			"History":        []model.Message{model.NewUserMessage(text)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := database.Run.UpdateOneID(turnID).SetState(run.StateFailed).SetCheckpoint(checkpoint).SetFinishedAt(2).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		failed, err := database.Event.Create().SetConversationID(chat.ID).SetTurnID(turnID).
			SetKind("state").SetBody("failed").SetCreatedAt(2).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		latest, err := app.endpoints().GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
		if err != nil {
			t.Fatal(err)
		}
		snapshot := latest.Msg
		edit := snapshot.EditableInput
		if edit == nil || !edit.Correction || edit.MessageId != messageID || edit.TurnId != turnID || edit.Draft != text {
			t.Fatalf("failed tool turn did not expose a correction target: %v", snapshot)
		}
		if len(snapshot.Turns) != 1 || snapshot.Turns[0].ContinueSequence != failed.ID || snapshot.RetryTurnId != "" {
			t.Fatalf("failed tool turn did not expose its checkpoint: %v", snapshot)
		}
	})
}
