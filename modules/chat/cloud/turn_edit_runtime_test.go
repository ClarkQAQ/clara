package conversation_test

import (
	"errors"
	"strings"
	"testing"

	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/model"
)

func TestPendingTurnEditKeepsLaterSubmissionsQueued(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	first := agenttest.SubmitTest(t, s, chat.ID, "First request.", "steer")
	job := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, job)
	if err != nil || state == nil {
		t.Fatalf("begin before reading original input: %v, %v", state, err)
	}
	if err := s.DB.Submission.Create().SetKey("pending-edit").SetConversationID(chat.ID).SetRole("user").
		SetBody("Revised request.").SetReplyTo(first.MessageID).SetEditSourceTurnID(first.TurnID).
		SetMode(submission.ModeSteer).SetStatus(submission.StatusPendingEdit).SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Finish(ctx, job, state, "stopped", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, "older-plan", nil); !errors.Is(err, host.ErrBusy) {
		t.Fatalf("plan approval skipped the edit: %v", err)
	}
	later := agenttest.SubmitTest(t, s, chat.ID, "Later request.", "steer")
	if later.Status != string(submission.StatusQueued) || later.TurnID != "" {
		t.Fatalf("later message skipped the edit: %+v", later)
	}
	if turn, err := s.Conversations.Send(ctx, "one", chat.ID, "Later legacy request.", "", "later-legacy", "user"); err != nil || turn != "" {
		t.Fatalf("legacy send skipped the edit: %q, %v", turn, err)
	}
	queue := agenttest.QueueTest(t, s, chat.ID)
	if queue.Paused || len(queue.Messages) != 3 || queue.Messages[0].ID != first.MessageID || queue.Messages[1].ID != later.MessageID {
		t.Fatalf("queue out of order: %+v", queue)
	}
	for _, action := range []string{"steer", "resume"} {
		if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, later.MessageID, action, queue.Version); !errors.Is(err, host.ErrBusy) {
			t.Fatalf("%s skipped the edit: %v", action, err)
		}
	}
	for _, action := range []string{"remove", "withdraw"} {
		if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, first.MessageID, action, queue.Version); !errors.Is(err, host.ErrBusy) {
			t.Fatalf("%s removed the reserved source: %v", action, err)
		}
	}
	if _, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, later.MessageID, "remove", queue.Version); err != nil {
		t.Fatalf("removing an unrelated queued message failed: %v", err)
	}
	if err := s.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
}

func TestAssociatedEditAddsRevisionWithoutChangingMessageBody(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	const original = "Prepare a short outline."
	const revised = "Prepare a full draft."
	first := agenttest.SubmitTest(t, s, chat.ID, original, "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	edited, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: revised, ReplyTo: first.MessageID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Submission.Update().Where(submission.KeyEQ(edited.MessageID)).SetEditSourceTurnID(first.TurnID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	probe := &agenttest.CapturedPromptModel{}
	s.Model = probe
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(probe.Calls) == 0 {
		t.Fatal("revision never reached the model")
	}
	found := false
	for _, entry := range probe.Calls[0].Prompt {
		for _, part := range entry.Content {
			text, ok := model.AsMessagePart[model.TextPart](part)
			if ok && strings.Contains(text.Text, "Earlier request for reference:\n"+original) &&
				strings.Contains(text.Text, "Revised request:\n"+revised) {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("revision prompt did not distinguish the original and revised requests")
	}
	stored, err := s.DB.Message.Query().Where(message.KeyEQ(edited.MessageID)).Only(ctx)
	if err != nil || stored.Body != revised || stored.ReplyTo != first.MessageID {
		t.Fatalf("revision changed visible input: %+v, %v", stored, err)
	}
}
