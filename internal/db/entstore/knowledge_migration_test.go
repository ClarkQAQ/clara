package entstore

import (
	"encoding/json"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/submission"
	"clara/internal/testutil/postgresfixture"
)

func TestInitializeMigratesKnowledgeReferences(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		checkKnowledgeReferencesMigration(t, "")
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		checkKnowledgeReferencesMigration(t, postgresfixture.DSN(t))
	})
}

func checkKnowledgeReferencesMigration(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	cfg := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	const history, pending, project = "\u5386\u53f2\u6d88\u606f", "\u5f85\u5904\u7406\u6d88\u606f", "\u5df2\u6709\u9879\u76ee"
	store, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var messageID, submissionID int64
	err = store.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Conversation.Create().SetID("chat").SetAccountID("owner").SetTitle(project).
			SetKind(conversation.KindOrdinary).SetUpdatedAt(1).Exec(ctx); err != nil {
			return err
		}
		if err := tx.SidebarGroup.Create().SetID("project").SetAccountID("owner").SetTitle(project).SetPosition(1).Exec(ctx); err != nil {
			return err
		}
		message, err := tx.Message.Create().SetKey("old-message").SetConversationID("chat").SetTurnID("old-turn").
			SetRole("user").SetBody(history).SetCreatedAt(1).Save(ctx)
		if err != nil {
			return err
		}
		messageID = message.ID
		item, err := tx.Submission.Create().SetKey("old-submission").SetConversationID("chat").SetBody(pending).
			SetMode(submission.ModeQueue).SetStatus(submission.StatusQueued).SetCreatedAt(1).Save(ctx)
		if err != nil {
			return err
		}
		submissionID = item.ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	_, previous, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	for _, table := range []string{"messages", "sidebar_groups", "submissions"} {
		if _, err := previous.ExecContext(ctx, "ALTER TABLE "+table+" DROP COLUMN knowledge_references"); err != nil {
			t.Fatalf("prepare previous %s schema: %v", table, err)
		}
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := InitializeServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	message, err := upgraded.Message.Get(ctx, messageID)
	if err != nil || message.Body != history {
		t.Fatalf("historical message after upgrade: %v, %v", message, err)
	}
	item, err := upgraded.Submission.Get(ctx, submissionID)
	if err != nil || item.Body != pending || item.Status != submission.StatusQueued || item.KnowledgeEdit {
		t.Fatalf("queued submission after upgrade: %v, %v", item, err)
	}
	group, err := upgraded.SidebarGroup.Get(ctx, "project")
	if err != nil || group.Title != project {
		t.Fatalf("project after upgrade: %v, %v", group, err)
	}
	for _, raw := range []json.RawMessage{message.KnowledgeReferences, item.KnowledgeReferences, group.KnowledgeReferences} {
		var refs []json.RawMessage
		if len(raw) > 0 && (json.Unmarshal(raw, &refs) != nil || len(refs) != 0) {
			t.Fatalf("historical row gained knowledge references: %s", raw)
		}
	}
	refs := json.RawMessage(`[{"spaceId":"new-space"}]`)
	if err := upgraded.SidebarGroup.UpdateOneID(group.ID).SetKnowledgeReferences(refs).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	group, err = upgraded.SidebarGroup.Get(ctx, group.ID)
	var stored []struct{ SpaceID string }
	if err != nil || json.Unmarshal(group.KnowledgeReferences, &stored) != nil || len(stored) != 1 || stored[0].SpaceID != "new-space" {
		t.Fatalf("project knowledge references after upgrade: %v, %v", group, err)
	}
}
