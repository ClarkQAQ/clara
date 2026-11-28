package agent

import (
	"errors"
	"strings"
	"testing"

	"clara-cloud/ent/message"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/testutil/postgresfixture"
)

func TestMessageKeyUpgrade(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkMessageKeyUpgrade(t, testService(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		store, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		checkMessageKeyUpgrade(t, testServiceWithDatabase(t, store, cfg))
	})
}

func checkMessageKeyUpgrade(t *testing.T, s *Service) {
	t.Helper()
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	old := SubmitInput{Text: "Recorded before the upgrade", RequestID: "old-request", Mode: "steer"}
	legacyID := chat.ID + ":user:" + old.RequestID
	if err := s.DB.Message.Create().SetKey(legacyID).SetConversationID(chat.ID).SetTurnID("").SetRole("user").
		SetBody(old.Text).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	retried, err := s.Submit(ctx, "one", chat.ID, old)
	if err != nil || retried.MessageID != legacyID || retried.Status != "delivered" {
		t.Fatalf("legacy receipt: %+v, %v", retried, err)
	}
	old.Text = "Changed after upgrade"
	if _, err := s.Submit(ctx, "one", chat.ID, old); !errors.Is(err, ErrInvalid) {
		t.Fatalf("changed retry: %v", err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)))

	input := SubmitInput{Text: "Recorded after the upgrade", RequestID: "new-request"}
	created, err := s.Submit(ctx, "one", chat.ID, input)
	if err != nil || len(created.MessageID) != 30 || !strings.HasPrefix(created.MessageID, "msg_") {
		t.Fatalf("new receipt: %+v, %v", created, err)
	}
	if retried, err := s.Submit(ctx, "one", chat.ID, input); err != nil || retried != created {
		t.Fatalf("new retry: %+v, %v", retried, err)
	}

	j, _ := supervisorTest(t, s)
	const bindingID = "binding_20261128T181924.942687000_17901a45d7486a3b6482"
	if err := s.DB.ChannelBinding.Create().SetID(bindingID).SetAccountID("one").SetPlatform("telegram").
		SetPeer("12345").SetCredential([]byte{1}).SetCredentialHash("hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	request := strings.Repeat("a", 64)
	legacyChannel := j.conversation + ":channel:" + request
	if err := s.DB.Message.Create().SetKey(legacyChannel).SetConversationID(j.conversation).SetTurnID(j.turn).SetRole("channel").
		SetBody("Old channel message").SetChannelID(bindingID).SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	turn, err := s.Clara.SendChannel(ctx, "one", j.conversation, "Old channel message", request, bindingID, "reply", []byte{1}, nil, nil, nil)
	if err != nil || turn != j.turn {
		t.Fatalf("legacy channel replay: %q, %v", turn, err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.ChannelIDEQ(bindingID)))

	const oldCall = "old-tool-call"
	legacyOutput := j.turn + ":send:" + oldCall
	output := SendOutput{Channel: "web", Text: "Already sent"}
	if err := s.DB.Message.Create().SetKey(legacyOutput).SetConversationID(j.conversation).SetTurnID(j.turn).SetRole("assistant").
		SetBody(output.Text).SetDeliveryState("delivered").SetCreatedAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	sent, err := s.Clara.SendOutput(ctx, "one", j.conversation, j.turn, oldCall, output)
	if err != nil || sent.ID != legacyOutput || sent.Status != "delivered" {
		t.Fatalf("legacy send receipt: %+v, %v", sent, err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.RoleEQ("assistant")))
}
