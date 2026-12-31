package conversation_test

import (
	"fmt"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	questiontool "clara/pkg/tool/question"
)

func TestQuoteQuestionPreservesDraftWithoutAnswering(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "ask", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	request, err := legacyQuestion(s, ctx, j, "ask", []questiontool.Question{
		{ID: "color", Text: "Color?", Options: []string{"Blue", "Red"}, OptionDescriptions: []string{"Default", ""}},
		{ID: "reason", Text: "Why?"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const quote = "Color?\n1. Blue — Default\n2. Red\n\nWhy?"
	in := chats.SubmitInput{Text: "  Explain the options.  ", Mode: "queue", ReplyTo: fmt.Sprintf("question:%d", request.Sequence), RequestID: "quote"}
	if _, err := s.Conversations.Submit(ctx, "one", agenttest.OrdinaryTest(t, s).ID, in); !ent.IsNotFound(err) {
		t.Fatalf("quoted a question from another conversation: %v", err)
	}
	for range 2 {
		if _, err := s.Conversations.Submit(ctx, "one", chat.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	queue := agenttest.QueueTest(t, s, chat.ID)
	if len(queue.Messages) != 1 {
		t.Fatalf("queued messages = %+v", queue.Messages)
	}
	item := queue.Messages[0]
	if item.Draft != in.Text || item.QuestionQuote != quote || item.ReplyTo != "" || len(item.QuestionReplies) != 0 {
		t.Fatalf("queued quote = %+v", item)
	}
	change, err := s.Conversations.ChangeQueue(ctx, "one", chat.ID, item.ID, "withdraw", queue.Version)
	if err != nil || change.Withdrawn == nil || change.Withdrawn.QuestionQuote != quote || change.Withdrawn.Draft != in.Text {
		t.Fatalf("withdrawn quote = %+v, %v", change.Withdrawn, err)
	}
	edited := chats.SubmitInput{Text: "Compare these options.", WithdrawnMessageID: item.ID}
	sent, err := s.Conversations.Submit(ctx, "one", chat.ID, edited)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chatlog.ReplyMessage(ctx, s.DB.Client, chat.ID, sent.MessageID); !ent.IsNotFound(err) {
		t.Fatalf("quoted steering appeared before delivery: %v", err)
	}
	if pending, err := chats.ReadQuestion(ctx, s.DB.Client, j.Turn, "ask"); err != nil || pending != request {
		t.Fatalf("question changed after quoting: %+v, %v", pending, err)
	}
	if err := s.Conversations.Answer(ctx, "one", chat.ID, j.Turn, request.Sequence, map[string]string{"color": "Blue", "reason": "Preference"}); err != nil {
		t.Fatal(err)
	}
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("resume after answer: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	message, err := chatlog.ReplyMessage(ctx, s.DB.Client, chat.ID, sent.MessageID)
	if err != nil || message.QuestionQuote != quote || message.Body != edited.Text || message.ReplyTo != "" || len(message.QuestionReplies) != 0 {
		t.Fatalf("sent quote = %+v, %v", message, err)
	}
}
