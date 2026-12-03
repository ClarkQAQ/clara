package entstore

import (
	"encoding/json"
	"testing"

	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/submission"
	"clara/internal/testutil/postgresfixture"
)

func TestInitializeMigratesPageConversationsToMetadata(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkPageConversationMetadataMigration(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkPageConversationMetadataMigration(t, postgresfixture.DSN(t)) })
}

func checkPageConversationMetadataMigration(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	store, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Conversation.Create().SetID("legacy-page-chat").SetAccountID("owner").SetKind(conversation.KindOrdinary).
		SetTitle("\u9875\u9762\u804a\u5929").SetUpdatedAt(42).SetKnowledgeSpaceID("space").SetKnowledgePageID("page").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	message, err := store.Message.Create().SetKey("legacy-input").SetConversationID("legacy-page-chat").SetTurnID("old-turn").
		SetRole("user").SetBody("\u4fdd\u7559\u65e7\u5386\u53f2").SetCreatedAt(23).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.Submission.Create().SetKey("legacy-pending").SetConversationID("legacy-page-chat").SetBody("\u4fdd\u7559\u5f85\u529e").
		SetMode(submission.ModeQueue).SetStatus(submission.StatusQueued).SetKnowledgeEdit(true).SetFingerprint("old-fingerprint").SetCreatedAt(24).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	_, oldDB, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range []struct{ table, name string }{
		{"conversations", "meta"}, {"conversation_create_requests", "meta"}, {"messages", "knowledge_context"}, {"submissions", "knowledge_context"},
	} {
		if _, err := oldDB.ExecContext(ctx, "ALTER TABLE "+column.table+" DROP COLUMN "+column.name); err != nil {
			t.Fatal(err)
		}
	}
	if err := oldDB.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := upgraded.Conversation.Get(ctx, "legacy-page-chat")
	if err != nil || chat.UpdatedAt != 42 || chat.KnowledgeSpaceID != "" || chat.KnowledgePageID != "" {
		t.Fatalf("legacy conversation identity/activity/binding: %+v, %v", chat, err)
	}
	var meta struct {
		Context struct{ Kind, SpaceID, PageID string }
	}
	if err := json.Unmarshal(chat.Meta, &meta); err != nil || meta.Context.Kind != "knowledge" || meta.Context.SpaceID != "space" || meta.Context.PageID != "page" {
		t.Fatalf("legacy metadata: %s, %v", chat.Meta, err)
	}
	history, err := upgraded.Message.Get(ctx, message.ID)
	if err != nil || history.Key != message.Key || history.Body != message.Body || history.CreatedAt != message.CreatedAt {
		t.Fatalf("legacy message changed: %+v, %v", history, err)
	}
	queued, err := upgraded.Submission.Get(ctx, pending.ID)
	if err != nil || queued.Body != pending.Body || queued.Status != pending.Status || !queued.KnowledgeEdit || queued.Fingerprint != pending.Fingerprint {
		t.Fatalf("legacy queue changed: %+v, %v", queued, err)
	}
	for _, raw := range []json.RawMessage{history.KnowledgeContext, queued.KnowledgeContext} {
		var ref struct{ SpaceID, PageID string }
		if err := json.Unmarshal(raw, &ref); err != nil || ref.SpaceID != "space" || ref.PageID != "page" {
			t.Fatalf("legacy context snapshot: %s, %v", raw, err)
		}
	}
	if err := upgraded.Conversation.Create().SetID("partially-migrated").SetAccountID("owner").SetKind(conversation.KindOrdinary).
		SetTitle("\u5df2\u6709\u4e0a\u4e0b\u6587").SetUpdatedAt(43).SetKnowledgeSpaceID("space").SetKnowledgePageID("page").
		SetMeta(json.RawMessage(`{"context":{"kind":"future"},"extension":true}`)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	explicit := json.RawMessage(`{"spaceId":"other-space","pageId":"other-page"}`)
	keptMessage, err := upgraded.Message.Create().SetKey("explicit-input").SetConversationID("partially-migrated").SetTurnID("old-turn").
		SetRole("user").SetBody("\u660e\u786e\u6307\u5b9a\u53e6\u4e00\u9875").SetCreatedAt(25).SetKnowledgeContext(explicit).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keptSubmission, err := upgraded.Submission.Create().SetKey("explicit-pending").SetConversationID("partially-migrated").SetBody("\u660e\u786e\u6307\u5b9a\u53e6\u4e00\u9875").
		SetMode(submission.ModeQueue).SetStatus(submission.StatusQueued).SetCreatedAt(26).SetKnowledgeContext(explicit).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgraded.migrateConversationMetadata(ctx); err != nil {
		t.Fatal(err)
	}
	keptMessage, err = upgraded.Message.Get(ctx, keptMessage.ID)
	if err != nil {
		t.Fatal(err)
	}
	keptSubmission, err = upgraded.Submission.Get(ctx, keptSubmission.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []json.RawMessage{keptMessage.KnowledgeContext, keptSubmission.KnowledgeContext} {
		var ref struct{ SpaceID, PageID string }
		if json.Unmarshal(raw, &ref) != nil || ref.SpaceID != "other-space" || ref.PageID != "other-page" {
			t.Fatalf("migration overwrote explicit context: %s", raw)
		}
	}
	keptChat, err := upgraded.Conversation.Get(ctx, "partially-migrated")
	if err != nil {
		t.Fatal(err)
	}
	var keptMeta map[string]any
	if json.Unmarshal(keptChat.Meta, &keptMeta) != nil || keptMeta["extension"] != true || keptMeta["context"].(map[string]any)["kind"] != "future" {
		t.Fatalf("migration overwrote existing metadata: %s", keptChat.Meta)
	}
	custom := json.RawMessage(`{"context":{"kind":"future"},"extension":{"retain":true}}`)
	if err := upgraded.Conversation.UpdateOneID(chat.ID).SetMeta(custom).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	restored, err := again.Conversation.Get(ctx, chat.ID)
	var object map[string]any
	if err != nil || json.Unmarshal(restored.Meta, &object) != nil || object["extension"] == nil {
		t.Fatalf("repeated initialization overwrote metadata: %+v, %v", restored, err)
	}
}
