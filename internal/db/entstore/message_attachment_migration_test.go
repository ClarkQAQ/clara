package entstore

import (
	"encoding/json"
	"slices"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/channelbinding"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"clara/internal/testutil/postgresfixture"
)

func TestMessageAttachmentMigration(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		testMessageAttachmentMigration(t, Config{DataRoot: t.TempDir()})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		testMessageAttachmentMigration(t, Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
	})
}

func testMessageAttachmentMigration(t *testing.T, config Config) {
	ctx := t.Context()
	store, err := Initialize(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("demo").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Conversation.Create().SetID("chat").SetAccountID("owner").SetKind(conversation.KindClara).SetTitle("chat").SetUpdatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const turn = "turn"
	input, err := store.Message.Create().SetKey("input").SetConversationID("chat").SetTurnID(turn).SetRole("user").
		SetBody("two files").SetCreatedAt(1).SetAttachments(json.RawMessage(`[{"path":"/a.png","name":"a.png"},{"path":"/b.txt","name":"b.txt"}]`)).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pure, err := store.Message.Create().SetKey("pure").SetConversationID("chat").SetTurnID(turn).SetRole("assistant").
		SetBody("\t ").SetReplyTo("input").SetReferenceSequence(42).SetCreatedAt(2).
		SetAttachments(json.RawMessage(`[{"path":"/c.png","name":"c.png"}]`)).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Message.Create().SetKey("legacy").SetConversationID("chat").SetTurnID(turn).SetRole("attachment").
		SetBody(`{"path":"/legacy.wav","name":"legacy.wav","mime":"audio/wav"}`).SetCreatedAt(3).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Conversation.UpdateOneID("chat").SetReadSequence(input.ID).SetBranchAfterMessageSequence(pure.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ContextOperation.Create().SetKey("fold").SetConversationID("chat").SetAction(contextoperation.ActionFold).
		SetState(contextoperation.StateCompleted).SetAfterMessageSequence(input.ID).SetStartedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := json.Marshal(map[string]any{"ReplyReminderFor": input.ID, "Complete": true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Run.Create().SetID(turn).SetConversationID("chat").SetSequence(1).SetKind(run.KindClara).
		SetState(run.StateQueued).SetStartedAt(1).SetCheckpoint(checkpoint).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.TurnInput.Create().SetTurnID(turn).SetMessageID(input.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ClaraMessageReaction.Create().SetMessageID(pure.ID).SetUserEmoji("👍").SetClaraEmoji("").SetVersion(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ConversationTitleJob.Create().SetConversationID("chat").SetTurnID(turn).SetMessageID(input.ID).SetPrivate(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ChannelBinding.Create().SetID("channel").SetAccountID("owner").SetPlatform(channelbinding.PlatformTelegram).
		SetEnabled(true).SetPeer("fixture").SetCredential([]byte("fixture")).SetCredentialHash("fixture").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ChannelInput.Create().SetMessageID(input.ID).SetBindingID("channel").SetReplyKey("reply").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	wantReport := AttachmentMigrationReport{Messages: 3, LegacyMessages: 3, Attachments: 4, AddedMessages: 2}
	if got, err := store.InspectAttachmentMigration(ctx); err != nil || got != wantReport {
		t.Fatalf("dry-run = %+v, %v", got, err)
	}
	if count := store.Message.Query().CountX(ctx); count != 3 {
		t.Fatalf("dry-run wrote rows: %d", count)
	}
	bad, err := store.Message.Create().SetKey("bad").SetConversationID("chat").SetTurnID(turn).
		SetRole("attachment").SetBody(`{"name":"missing-path"}`).SetCreatedAt(4).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MigrateMessageAttachments(ctx); err == nil {
		t.Fatal("migration accepted an incomplete attachment")
	}
	if untouched, err := store.Message.Get(ctx, input.ID); err != nil || untouched.Key != input.Key {
		t.Fatalf("failed migration changed a legacy row: %+v, %v", untouched, err)
	}
	if err := store.Message.DeleteOneID(bad.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := store.MigrateMessageAttachments(ctx); err != nil || got != wantReport {
		t.Fatalf("migration = %+v, %v", got, err)
	}
	rows, err := store.Message.Query().Order(ent.Asc(message.FieldID)).All(ctx)
	if err != nil || len(rows) != 5 {
		t.Fatalf("messages after migration = %d, %v", len(rows), err)
	}
	keys := make([]string, len(rows))
	for i, row := range rows {
		keys[i] = row.Key
	}
	if !slices.Equal(keys, []string{"input", MessageAttachmentKey("input", 0), MessageAttachmentKey("input", 1), "pure", "legacy"}) ||
		rows[0].Body != "two files" || len(rows[0].Attachment) != 0 || rows[1].Role != "user" || rows[1].SendKey != "input" ||
		rows[2].SendKey != "input" || rows[3].ReplyTo != "input" || rows[3].Body != "" ||
		rows[4].Role != "assistant" || rows[4].Body != "" || len(rows[4].Attachment) == 0 {
		t.Fatalf("unexpected migrated messages: %v", rows)
	}
	if rows[0].ReferenceSequence != input.ID || rows[1].ReferenceSequence != 0 || rows[2].ReferenceSequence != 0 || rows[3].ReferenceSequence != pure.ReferenceSequence {
		t.Fatalf("migration changed message references: %v", rows)
	}
	chat, err := store.Conversation.Get(ctx, "chat")
	if err != nil || chat.ReadSequence != rows[2].ID || chat.BranchAfterMessageSequence != rows[3].ID {
		t.Fatalf("conversation boundaries = %+v, %v", chat, err)
	}
	op, err := store.ContextOperation.Query().Only(ctx)
	if err != nil || op.AfterMessageSequence != rows[2].ID {
		t.Fatalf("context boundary = %+v, %v", op, err)
	}
	dep, err := store.TurnInput.Query().Only(ctx)
	if err != nil || dep.MessageID != rows[0].ID {
		t.Fatalf("input relation = %+v, %v", dep, err)
	}
	reaction, err := store.ClaraMessageReaction.Query().Only(ctx)
	if err != nil || reaction.MessageID != rows[3].ID {
		t.Fatalf("reaction relation = %+v, %v", reaction, err)
	}
	job, err := store.ConversationTitleJob.Query().Only(ctx)
	if err != nil || job.MessageID == nil || *job.MessageID != rows[0].ID {
		t.Fatalf("title job relation = %+v, %v", job, err)
	}
	channel, err := store.ChannelInput.Query().Only(ctx)
	if err != nil || channel.MessageID != rows[0].ID {
		t.Fatalf("channel relation = %+v, %v", channel, err)
	}
	migratedRun, err := store.Run.Get(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	var pending struct {
		ReplyReminderFor int64
		Complete         bool
	}
	if err := json.Unmarshal(migratedRun.Checkpoint, &pending); err != nil || pending.ReplyReminderFor != rows[0].ID || !pending.Complete {
		t.Fatalf("checkpoint = %+v, %v", pending, err)
	}
	if again, err := store.MigrateMessageAttachments(ctx); err != nil || again != (AttachmentMigrationReport{Messages: 5}) {
		t.Fatalf("repeated migration = %+v, %v", again, err)
	}
}
