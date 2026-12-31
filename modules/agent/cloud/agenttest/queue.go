package agenttest

import (
	"context"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud"
	chats "clara/internal/selected/chat/cloud"
	runevents "clara/internal/selected/chat/cloud/events"
	turnstate "clara/internal/selected/chat/cloud/turn"
)

func SubmitTest(t *testing.T, s *agent.Service, conversation, text, mode string) chats.SubmissionResult {
	t.Helper()
	result, err := s.Conversations.Submit(context.Background(), "one", conversation, chats.SubmitInput{Text: text, Mode: mode, RequestID: text})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func QueueTest(t *testing.T, s *agent.Service, c string) chats.Queue {
	t.Helper()
	q, err := s.Conversations.MessageQueue(context.Background(), "one", c)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func NextJob(t *testing.T, s *agent.Service, c string) turnstate.Job {
	t.Helper()
	current, err := s.DB.Client.Run.Query().Where(run.ConversationIDEQ(c), runevents.ActiveRunState()).WithConversation().Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	chat := current.Edges.Conversation
	plan := chat.PlanMode
	if current.PlanMode != nil {
		plan = *current.PlanMode
	}
	return turnstate.Job{
		Identity:    turnstate.Identity{Turn: current.ID, Conversation: chat.ID, Account: chat.AccountID, Kind: string(chat.Kind), PlanID: current.PlanID},
		Title:       chat.Title,
		Cwd:         chat.Cwd,
		ModelAlias:  current.ModelAlias,
		Effort:      current.ReasoningEffort,
		RuntimeMode: current.RuntimeMode,
		Plan:        plan,
		Temporary:   chat.Temporary,
	}
}

func Transcript(t *testing.T, s *agent.Service, c string) []string {
	t.Helper()
	rows, err := s.DB.Message.Query().Where(message.ConversationIDEQ(c)).Order(ent.Asc(message.FieldID)).All(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var result []string
	for _, row := range rows {
		result = append(result, row.Role+":"+row.Body)
	}
	return result
}

func FinishedRun(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not finish")
	}
}
