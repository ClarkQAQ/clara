package blob

import (
	"testing"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/testutil"
)

func TestProjectInstructionsUpgrade(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store, err := db.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := testutil.Account(ctx, store, "one", "owner@project.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.For(db.Conversations).ExecContext(ctx, `
		DROP TRIGGER goal_inserted;
		DROP TRIGGER goal_updated;
		DROP TRIGGER goal_deleted;
		DROP TRIGGER context_usage_turn_deleted;
		DROP TRIGGER context_usage_resident_run_deleted;
		DROP TRIGGER context_usage_floor_advanced;
		DROP INDEX context_finished_turns;
		DROP INDEX context_finished_resident_runs;
		DROP TABLE agent_context_run_usage;
		DROP TABLE automation_messages;
		DROP INDEX automation_pending_runs;
		ALTER TABLE automation_runs DROP COLUMN next_attempt_at;
		ALTER TABLE automations DROP COLUMN kind;
		ALTER TABLE automations DROP COLUMN inbox_token_hash;
		ALTER TABLE automations DROP COLUMN inbox_token_ciphertext;
		ALTER TABLE automations DROP COLUMN trigger_revision;
		ALTER TABLE automations DROP COLUMN imap_host;
		ALTER TABLE automations DROP COLUMN imap_port;
		ALTER TABLE automations DROP COLUMN imap_username;
		ALTER TABLE automations DROP COLUMN imap_mailbox;
		ALTER TABLE automations DROP COLUMN imap_password;
		ALTER TABLE automations DROP COLUMN imap_uid_validity;
		ALTER TABLE automations DROP COLUMN imap_last_uid;
		ALTER TABLE automations DROP COLUMN imap_next_check_at;
		ALTER TABLE automations DROP COLUMN imap_last_checked_at;
		ALTER TABLE automations DROP COLUMN imap_error;
		DROP TABLE clara_message_reaction_calls;
		DROP TABLE clara_message_reactions;
		DROP TABLE message_feedback_snapshot_items;
		DROP TABLE message_feedback;
		ALTER TABLE messages DROP COLUMN feedback_revision;
		ALTER TABLE messages DROP COLUMN feedback;
		ALTER TABLE messages DROP COLUMN question_quote;
		ALTER TABLE submissions DROP COLUMN question_quote;
		DROP TABLE question_waits;
		CREATE TABLE question_waits (
		  turn_id TEXT PRIMARY KEY,
		  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
		  call_id TEXT NOT NULL,
		  sequence INTEGER NOT NULL REFERENCES events(sequence) ON DELETE CASCADE
		);
		DROP TABLE project_instruction_migrations;
		ALTER TABLE sidebar_groups ADD COLUMN memory_mode TEXT NOT NULL DEFAULT 'default';
		ALTER TABLE sidebar_groups ADD COLUMN instructions TEXT NOT NULL DEFAULT '';
		INSERT INTO sidebar_groups(id,account_id,title,position,memory_mode,instructions)
		VALUES('group-test','one','Rules',0,'project','旧项目规则');
		INSERT INTO conversations(id,account_id,title,kind,updated_at,group_id)
		VALUES('chat','one','chat','ordinary',1,'group-test');
		PRAGMA user_version=18;`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = db.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := config.Env{DataRoot: root, BlobBackend: "localfs", MaxFileBytes: 1 << 20, QuotaStorageBytes: 1}
	for range 2 {
		files, err := New(ctx, store, cfg)
		if err != nil {
			t.Fatal(err)
		}
		body, err := files.Scope(ProjectInstructions).Read(ctx, "one", ProjectInstructionsFile("group-test"))
		if err != nil || string(body) != "旧项目规则" {
			t.Fatalf("migrated rules: %q, %v", body, err)
		}
	}
	var pending int
	var scope string
	conversations := store.For(db.Conversations)
	if err := conversations.QueryRowContext(ctx, "SELECT count(*) FROM project_instruction_migrations").Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending migrations: %d, %v", pending, err)
	}
	if err := conversations.QueryRowContext(ctx, "SELECT memory_scope FROM conversation_memory_scope WHERE id='chat'").Scan(&scope); err != nil || scope != "" {
		t.Fatalf("project retained the old memory mode: %q, %v", scope, err)
	}
}
