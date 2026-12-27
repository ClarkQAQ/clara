package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/submission"
	"clara/internal/testutil/postgresfixture"
)

func TestBranchGroupUpgrade(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		checkBranchGroupUpgrade(t, Config{DataRoot: t.TempDir()})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		checkBranchGroupUpgrade(t, Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
	})
}

func checkBranchGroupUpgrade(t *testing.T, cfg Config) {
	t.Helper()
	ctx := t.Context()
	openStore := func() *Store {
		t.Helper()
		start := time.Now()
		db, err := Initialize(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		t.Logf("initialize: %s", time.Since(start))
		return db
	}
	db := openStore()
	db.Account.Create().SetID("owner").SetEmail("one@example.test").SetPasswordHash("").SetCreatedAt(0).ExecX(ctx)
	chat := func(id, source string, kind conversation.Kind) *ent.Conversation {
		return db.Conversation.Create().SetID(id).SetAccountID("owner").SetTitle(id).SetKind(kind).
			SetBranchSourceID(source).SetUpdatedAt(1).SaveX(ctx)
	}
	chat("personal", "", conversation.KindClara)
	chat("ordinary", "", conversation.KindOrdinary)
	branch := chat("child", "deleted", conversation.KindOrdinary)
	chat("grandchild", branch.ID, conversation.KindOrdinary)
	create := func(chat, key, role, body string) *ent.MessageCreate {
		return db.Message.Create().SetConversationID(chat).SetKey(key).SetRole(role).SetBody(body).SetTurnID("").SetCreatedAt(1)
	}
	create("personal", "callback", "callback", "").ExecX(ctx)
	create("ordinary", "unlinked", "user", "").ExecX(ctx)
	file := json.RawMessage(`{"path":"/a","name":"a.txt"}`)
	for _, name := range []string{"child", "grandchild"} {
		var writes []*ent.MessageCreate
		for i := range 49 {
			writes = append(writes, create(name, fmt.Sprintf("%s-input-%d", name, i), "user", "input"),
				create(name, fmt.Sprintf("%s-reply-%d", name, i), "assistant", "output"))
		}
		key := BranchMessageKey("child", "file_a")
		oldKey := "child:file_old"
		if name == "grandchild" {
			key = BranchMessageKey(name, key)
			oldKey = BranchMessageKey(name, oldKey)
		}
		root := name + "-root"
		writes = append(writes,
			create(name, root, "user", "hello"),
			create(name, name+"-input-file", "user", "").SetSendKey(root).SetAttachment(file),
			create(name, key, "assistant", "").SetAttachment(file),
			create(name, name+"-reply", "assistant", "[name](attachment:file_a) [same](attachment:unknown) [old](attachment:file_old)").SetReplyTo(root),
			create(name, name+"-unverified", "assistant", "").SetAttachment(file),
			create(name, oldKey, "assistant", "").SetAttachment(file),
			create(name, name+"-pure-input", "user", "only files"),
			create(name, name+"-pure-output", "assistant", "").SetAttachment(file),
			create(name, name+"-other", "user", "other"),
			create(name, name+"-pending", "channel", ""),
			create(name, name+"-linked", "user", "already run").SetTurnID("run"))
		rows := db.Message.CreateBulk(writes...).SaveX(ctx)
		db.Submission.Create().SetKey(name + "-pending").SetConversationID(name).SetMode(submission.ModeQueue).
			SetStatus(submission.StatusQueued).SetBody("").SetCreatedAt(1).ExecX(ctx)
		db.Conversation.UpdateOneID(name).SetBranchAfterMessageSequence(rows[len(rows)-1].ID).ExecX(ctx)
		create(name, name+"-after", "assistant", "after").ExecX(ctx)
	}
	branch = db.Conversation.GetX(ctx, branch.ID)
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if err := backfillBranch(ctx, tx, branch); err != nil {
			return err
		}
		return context.Canceled
	}); !errors.Is(err, context.Canceled) || db.Message.Query().Where(message.DisplayGroupIDNotNil()).ExistX(ctx) {
		t.Fatalf("interrupted upgrade did not roll back: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, pool, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"DROP INDEX messages_branch_files", "ALTER TABLE messages DROP COLUMN display_group_id", "ALTER TABLE messages DROP COLUMN attachment_link_id"} {
		if _, err := pool.ExecContext(ctx, query); err != nil {
			t.Fatal(errors.Join(err, pool.Close()))
		}
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	var original map[string]snapshotTable
	layout := make(map[string][]string)
	if cfg.DatabaseURL == "" {
		original = snapshotContents(t, ctx, cfg.DataRoot, layout)
	}
	var first []byte
	for pass := range 2 {
		db = openStore()
		for _, name := range []string{"child", "grandchild"} {
			rows := db.Message.Query().Where(message.ConversationIDEQ(name)).Order(message.ByID()).AllX(ctx)
			if len(rows) != 110 {
				t.Fatal(len(rows))
			}
			group := rows[98].DisplayGroupID
			if group == "" || group == rows[97].DisplayGroupID || group == rows[104].DisplayGroupID {
				t.Fatalf("bad group boundary in %s", name)
			}
			for _, row := range rows[98:104] {
				if row.DisplayGroupID != group || row.TurnID != "" {
					t.Fatalf("inconsistent group: %v", row)
				}
			}
			if rows[100].AttachmentLinkID != "file_a" || rows[102].AttachmentLinkID != "" || rows[103].AttachmentLinkID != "file_old" ||
				rows[104].DisplayGroupID != rows[105].DisplayGroupID || rows[105].DisplayGroupID == rows[106].DisplayGroupID {
				t.Fatalf("bad file groups: %v", rows[100:107])
			}
			for _, row := range rows[107:] {
				if row.DisplayGroupID != "" {
					t.Fatalf("unexpected group for %s", row.Key)
				}
			}
		}
		if db.Message.Query().Where(message.KeyIn("callback", "unlinked"), message.DisplayGroupIDNotNil()).ExistX(ctx) {
			t.Fatal("group assigned outside inherited history")
		}
		body, err := json.Marshal(db.Message.Query().Order(message.ByID()).AllX(ctx))
		if err != nil {
			t.Fatal(err)
		}
		if pass == 0 {
			first = body
		} else if !bytes.Equal(first, body) {
			t.Fatal("restart changed migrated messages")
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if original != nil && !maps.Equal(original, snapshotContents(t, ctx, cfg.DataRoot, layout)) {
			t.Fatal("upgrade changed existing columns")
		}
	}
}
