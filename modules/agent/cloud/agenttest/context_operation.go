package agenttest

import (
	"encoding/json"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/model"
)

func SeedManualContext(t *testing.T, s *agent.Service, clara bool) (*ent.Conversation, []byte) {
	t.Helper()
	ctx := t.Context()
	c, err := s.Conversations.Create(ctx, "one", "context", clara)
	if err != nil {
		t.Fatal(err)
	}
	history, err := json.Marshal([]model.Message{
		model.NewUserMessage("old context"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "old answer"}}},
		model.NewUserMessage("latest context"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(history).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey(c.ID + ":old").SetConversationID(c.ID).SetTurnID("").
		SetRole("user").SetBody("old context").SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	return c, history
}
