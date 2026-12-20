package agent

import (
	"errors"
	"strings"
	"testing"

	"clara/internal/config"
	"clara/internal/db/ent/message"
	"clara/internal/db/entstore"
	"clara/internal/testutil/postgresfixture"
)

func TestMessageKeyRetries(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkMessageKeyRetries(t, testService(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		store, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		checkMessageKeyRetries(t, testServiceWithDatabase(t, store, cfg))
	})
}

func checkMessageKeyRetries(t *testing.T, s *Service) {
	t.Helper()
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	input := SubmitInput{Text: "Hello", RequestID: "new-request"}
	created, err := s.Submit(ctx, "one", chat.ID, input)
	if err != nil || len(created.MessageID) != 30 || !strings.HasPrefix(created.MessageID, "msg_") {
		t.Fatalf("new receipt: %+v, %v", created, err)
	}
	if retried, err := s.Submit(ctx, "one", chat.ID, input); err != nil || retried != created {
		t.Fatalf("new retry: %+v, %v", retried, err)
	}

	input.Text = "Changed"
	if _, err := s.Submit(ctx, "one", chat.ID, input); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed retry: %v", err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)))
	j, _ := supervisorTest(t, s)
	const bindingID = "binding_20261128T181924.942687000_17901a45d7486a3b6482"
	if err := s.DB.ChannelBinding.Create().SetID(bindingID).SetAccountID("one").SetPlatform("telegram").
		SetPeer("12345").SetCredential([]byte{1}).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	request := strings.Repeat("a", 64)
	channelKey := inputMessageKey(j.conversation, "channel", request, "", false)
	if err := s.DB.Message.Create().SetKey(channelKey).SetConversationID(j.conversation).SetTurnID(j.turn).SetRole("channel").
		SetBody("Old channel message").SetChannelID(bindingID).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	turn, err := s.Clara.SendChannel(ctx, "one", j.conversation, "Old channel message", request, bindingID, "reply", []byte{1}, nil, nil, nil)
	if err != nil || turn != j.turn {
		t.Fatalf("channel replay: %q, %v", turn, err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.ChannelIDEQ(bindingID)))

	const oldCall = "old-tool-call"
	outputKey := outputMessageKey(j.turn, oldCall)
	output := SendOutput{Channel: "web", Text: "Already sent"}
	if err := s.DB.Message.Create().SetKey(outputKey).SetConversationID(j.conversation).SetTurnID(j.turn).SetRole("assistant").
		SetBody(output.Text).SetDeliveryState("delivered").SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	sent, err := s.Clara.SendOutput(ctx, "one", j.conversation, j.turn, oldCall, output)
	if err != nil || sent.ID != outputKey || sent.Status != "delivered" {
		t.Fatalf("send receipt: %+v, %v", sent, err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.RoleEQ("assistant")))
}
