package conversation_test

import (
	"errors"
	"strings"
	"testing"

	"clara/ent/cloud/message"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
)

func TestMessageKeyRetries(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkMessageKeyRetries(t, agenttest.New(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		db, err := store.Initialize(t.Context(), store.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		checkMessageKeyRetries(t, agenttest.TestServiceWithDatabase(t, db, cfg))
	})
}

func checkMessageKeyRetries(t *testing.T, s *agent.Service) {
	t.Helper()
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	input := chats.SubmitInput{Text: "Hello", RequestID: "new-request"}
	created, err := s.Conversations.Submit(ctx, "one", chat.ID, input)
	if err != nil || len(created.MessageID) != 30 || !strings.HasPrefix(created.MessageID, "msg_") {
		t.Fatalf("new receipt: %+v, %v", created, err)
	}
	if retried, err := s.Conversations.Submit(ctx, "one", chat.ID, input); err != nil || retried != created {
		t.Fatalf("new retry: %+v, %v", retried, err)
	}

	input.Text = "Changed"
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, input); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("changed retry: %v", err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)))
	j, _ := agenttest.SupervisorTest(t, s)
	const bindingID = "binding_20261128T181924.942687000_17901a45d7486a3b6482"
	if err := s.DB.ChannelBinding.Create().SetID(bindingID).SetAccountID("one").SetPlatform("telegram").
		SetPeer("12345").SetCredential([]byte{1}).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	request := strings.Repeat("a", 64)
	channelKey := chatlog.InputMessageKey(j.Conversation, "channel", request, "", false)
	if err := s.DB.Message.Create().SetKey(channelKey).SetConversationID(j.Conversation).SetTurnID(j.Turn).SetRole("channel").
		SetBody("Old channel message").SetChannelID(bindingID).SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.SendChannel(ctx, "one", j.Conversation, "Old channel message", request, bindingID, "reply", []byte{1}, nil, nil, nil)
	if err != nil || turn != j.Turn {
		t.Fatalf("channel replay: %q, %v", turn, err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.ChannelIDEQ(bindingID)))

	const oldCall = "old-tool-call"
	outputKey := chatlog.OutputMessageKey(j.Turn, oldCall)
	output := chatlog.SendOutput{Channel: "web", Text: "Already sent"}
	if err := s.DB.Message.Create().SetKey(outputKey).SetConversationID(j.Conversation).SetTurnID(j.Turn).SetRole("assistant").
		SetBody(output.Text).SetDeliveryState("delivered").SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	sent, err := s.Messages.SendOutput(ctx, "one", j.Conversation, j.Turn, oldCall, output)
	if err != nil || sent.ID != outputKey || sent.Status != "delivered" {
		t.Fatalf("send receipt: %+v, %v", sent, err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.RoleEQ("assistant")))
}
