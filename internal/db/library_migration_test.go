package db

import "testing"

func TestLibraryMigrationKeepsHistoryAndWorkspacePaths(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	store, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	files := store.For(Files)
	if _, err := files.ExecContext(ctx, `
DROP TRIGGER index_file_delete;
DROP TRIGGER index_file_replace;
DROP TABLE index_documents_fts;
DROP TABLE index_documents;
DROP VIEW storage_refs;
DROP VIEW active_files;
DROP TABLE trash_files;
DROP TABLE trash_items;
DROP TABLE special_legacy_paths;
DROP TABLE special_files;
INSERT INTO account_owners VALUES('one'),('two');
INSERT INTO blobs VALUES('sticker',0,5,1),('override',0,8,1),('base',0,4,1),('regular',0,7,1),('private',0,3,1),('memory',0,6,1);
INSERT INTO files VALUES
('one','/.agents',NULL,2147484141,1),('one','/.agents/stickers',NULL,2147484141,1),
('one','/.agents/stickers/fun.png','sticker',384,1),('two','/.agents/stickers/fun.png','private',384,1),
('one','/AGENTS.override.md','override',384,1),('one','/AGENTS.md','base',384,1),('one','/regular.txt','regular',384,1),
('one','/.agents/MEMORY.md','memory',384,1);
PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.For(Conversations).ExecContext(ctx, `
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
DROP TABLE question_waits;
CREATE TABLE question_waits (
  turn_id TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  call_id TEXT NOT NULL,
  sequence INTEGER NOT NULL REFERENCES events(sequence) ON DELETE CASCADE
);
ALTER TABLE messages DROP COLUMN question_quote;
ALTER TABLE submissions DROP COLUMN question_quote;
DROP TABLE project_instruction_migrations;
ALTER TABLE sidebar_groups ADD COLUMN memory_mode TEXT NOT NULL DEFAULT 'default';
ALTER TABLE sidebar_groups ADD COLUMN instructions TEXT NOT NULL DEFAULT '';
INSERT INTO account_owners VALUES('one'),('two');
INSERT INTO sidebar_groups(id,account_id,title,position,workspace_access) VALUES('isolated','one','Project',0,0);
INSERT INTO conversations(id,account_id,title,kind,updated_at,cwd,avatar_path,group_id) VALUES
('chat','one','Chat','ordinary',1,'local:///.agents/stickers','/.agents/stickers/fun.png',''),
('project','one','Project','ordinary',1,'local:///.agents/projects/isolated/nested','','isolated'),
('remote','one','Remote','clara',1,'sftp://device/work','',''),
('foreign','two','Other','ordinary',1,'local:///','','');
INSERT INTO messages(id,conversation_id,turn_id,role,body,attachments,created_at) VALUES
('message','chat','','assistant','sent','[{"path":"/.agents/stickers/fun.png","name":"fun.png"},{"path":"/regular.txt","name":"regular.txt"},"unrelated",true,null]',1),
('bad','chat','','assistant','sent','["not a file"]',1),
('memory','chat','','assistant','old memory','[{"path":"/.agents/MEMORY.md","name":"MEMORY.md"}]',1);
INSERT INTO channel_bindings(id,account_id,platform,peer,credential,credential_hash,enabled) VALUES('channel','one','telegram','peer',x'00','key',1);
INSERT INTO channel_outbox(id,turn_id,message_id,binding_id,credential,body,reply_key,files) VALUES
('out','turn','message','channel',x'00','sent','','[{"path":"/.agents/stickers/fun.png","name":"fun.png"}]');
PRAGMA user_version=17;`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	conversations := store.For(Conversations)
	for id, want := range map[string]string{"chat": "local:///mnt/stickers", "project": "local:///mnt/space/nested", "remote": "sftp://device/work", "foreign": "local:///mnt/space"} {
		var got string
		if err := conversations.QueryRowContext(ctx, `SELECT cwd FROM conversations WHERE id=?`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("%s cwd = %q, want %q: %v", id, got, want, err)
		}
	}
	var copyPath, outbox, avatar, legacy, regular string
	if err := conversations.QueryRowContext(ctx, `SELECT json_extract(attachments,'$[0].path'),json_extract(attachments,'$[0].legacy_path'),json_extract(attachments,'$[1].path') FROM messages WHERE id='message'`).Scan(&copyPath, &legacy, &regular); err != nil {
		t.Fatal(err)
	}
	if err := conversations.QueryRowContext(ctx, `SELECT json_extract(files,'$[0].path') FROM channel_outbox WHERE id='out'`).Scan(&outbox); err != nil {
		t.Fatal(err)
	}
	if err := conversations.QueryRowContext(ctx, `SELECT avatar_path FROM conversations WHERE id='chat'`).Scan(&avatar); err != nil {
		t.Fatal(err)
	}
	if copyPath == "" || copyPath != outbox || copyPath != avatar || copyPath == legacy || legacy != "/.agents/stickers/fun.png" || regular != "/regular.txt" {
		t.Fatalf("history references: %q %q %q %q %q", copyPath, outbox, avatar, legacy, regular)
	}
	files = store.For(Files)
	if _, err := files.ExecContext(ctx, `DELETE FROM special_files WHERE account_id='one' AND kind='stickers'`); err != nil {
		t.Fatal(err)
	}
	var snapshot, active, backup string
	if err := files.QueryRowContext(ctx, `SELECT
		(SELECT digest FROM files WHERE account_id='one' AND path=?),
		(SELECT digest FROM special_files WHERE account_id='one' AND kind='instructions'),
		(SELECT digest FROM special_files WHERE account_id='one' AND kind='legacy_instructions')`, copyPath).Scan(&snapshot, &active, &backup); err != nil || snapshot != "sticker" || active != "override" || backup != "base" {
		t.Fatalf("migrated content: %q %q %q %v", snapshot, active, backup, err)
	}
	var memoryPath string
	if err := conversations.QueryRowContext(ctx, `SELECT json_extract(attachments,'$[0].path') FROM messages WHERE id='memory'`).Scan(&memoryPath); err != nil {
		t.Fatal(err)
	}
	var memorySnapshot, savedMemory string
	var oldMemory int
	if err := files.QueryRowContext(ctx, `SELECT
		(SELECT digest FROM files WHERE account_id='one' AND path=?),
		(SELECT digest FROM special_files WHERE account_id='one' AND kind='memory' AND path='/MEMORY.md'),
		(SELECT count(*) FROM files WHERE account_id='one' AND path='/.agents/MEMORY.md')`, memoryPath).
		Scan(&memorySnapshot, &savedMemory, &oldMemory); err != nil || memorySnapshot != "memory" || savedMemory != "memory" || oldMemory != 0 {
		t.Fatalf("migrated memory: %s %s %d %v", memorySnapshot, savedMemory, oldMemory, err)
	}
}
