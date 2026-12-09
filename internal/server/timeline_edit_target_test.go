package server

import (
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"clara/internal/agent"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/db/ent/agentcontext"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/internal/db/ent/turninput"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/pkg/model"
)

func TestTimelineOffersCorrectionWithContinuation(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, database, "timeline-correction@example.test", false)
		accounts := auth.Service{DB: database, Config: config.Env{SessionTTL: time.Hour}}
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, slog.Default())
		app := Server{Auth: accounts, Agents: agents, Log: slog.Default()}
		chat, err := agents.Create(ctx, owner.ID, "Correction", false)
		if err != nil {
			t.Fatal(err)
		}
		const text = "Original text"
		first, err := app.SendMessage(ctx, preferenceRequest(&v1.SendMessageRequest{Id: chat.ID, Text: text}, token))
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
		latest, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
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
