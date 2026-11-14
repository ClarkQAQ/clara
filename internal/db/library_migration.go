package db

import (
	"context"
	"database/sql"
	"fmt"
)

// Keep existing attachments independent of assets that can be replaced or deleted.
// The files migration records source paths so this step can safely resume after a restart.
func (s *Store) migrateLibraryAttachments(ctx context.Context) error {
	var pending bool
	if err := s.For(Files).QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM special_legacy_paths)`).Scan(&pending); err != nil || !pending {
		return err
	}
	return s.Atomic(ctx, []Module{Files}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE attachment_migration (
			account_id TEXT, old_path TEXT, new_path TEXT, digest TEXT, mode INTEGER, modified_at INTEGER,
			used INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(account_id,old_path));
			INSERT INTO attachment_migration(account_id,old_path,new_path,digest,mode,modified_at)
			SELECT l.account_id,l.old_path,'/.clara-history-' || lower(hex(randomblob(16))),s.digest,s.mode,s.modified_at
			FROM files.special_legacy_paths l JOIN files.special_files s USING(account_id,kind,path)
			WHERE s.digest IS NOT NULL;`); err != nil {
			return err
		}
		type field struct{ table, column, account, condition string }
		for _, f := range []field{
			{"messages", "attachments", "(SELECT account_id FROM conversations WHERE id=row.conversation_id)", "1"},
			{"messages", "callback", "(SELECT account_id FROM conversations WHERE id=row.conversation_id)", "row.role='callback'"},
			{"submissions", "attachments", "(SELECT account_id FROM conversations WHERE id=row.conversation_id)", "1"},
			{"channel_outbox", "files", "(SELECT account_id FROM channel_bindings WHERE id=row.binding_id)", "1"},
			{"delegations", "result", "(SELECT account_id FROM conversations WHERE id=row.source_agent_id)", "1"},
			{"resident_events", "body", "(SELECT account_id FROM conversations WHERE id=row.agent_id)", "row.kind='delegation'"},
		} {
			array := "row." + f.column
			if f.column == "callback" || f.column == "result" || f.table == "resident_events" {
				array = "json_extract(CASE WHEN json_valid(" + array + ") THEN " + array + " ELSE '{}' END,'$.attachments')"
			}
			array = "CASE WHEN json_type(CASE WHEN json_valid(" + array + ") THEN " + array + " ELSE 'null' END)='array' THEN " + array + " ELSE '[]' END"
			oldPath := "CASE WHEN item.type='object' THEN json_extract(item.value,'$.path') END"
			match := "a.account_id=" + f.account + " AND a.old_path=" + oldPath
			refs := " FROM json_each(" + array + ") item "
			mark := fmt.Sprintf(`UPDATE attachment_migration SET used=1 WHERE used=0 AND (account_id,old_path) IN (
				SELECT %s,%s FROM %s row JOIN json_each(%s) item WHERE %s)`, f.account, oldPath, f.table, array, f.condition)
			if _, err := tx.ExecContext(ctx, mark); err != nil {
				return err
			}
			replacement := `(SELECT json_group_array(json(value)) FROM (SELECT
				CASE WHEN a.new_path IS NOT NULL THEN json_set(item.value,'$.path',a.new_path,'$.legacy_path',a.old_path)
				WHEN item.type IN ('array','object') THEN item.value
				WHEN item.type IN ('true','false') THEN item.type ELSE json_quote(item.value) END AS value` + refs +
				`LEFT JOIN attachment_migration a ON ` + match + ` ORDER BY item.key))`
			if f.column == "callback" || f.column == "result" || f.table == "resident_events" {
				replacement = "json_set(row." + f.column + ",'$.attachments',json(" + replacement + "))"
			}
			rewrite := fmt.Sprintf(`UPDATE %s AS row SET %s=%s WHERE %s AND EXISTS (SELECT 1%s
				JOIN attachment_migration a ON %s)`, f.table, f.column, replacement, f.condition, refs, match)
			if _, err := tx.ExecContext(ctx, rewrite); err != nil {
				return err
			}
		}
		for _, statement := range []string{
			`UPDATE attachment_migration AS a SET used=1 WHERE EXISTS (
				SELECT 1 FROM conversations c WHERE c.account_id=a.account_id AND c.avatar_path=a.old_path)`,
			`UPDATE conversations AS c SET avatar_path=(SELECT a.new_path FROM attachment_migration a
				WHERE a.account_id=c.account_id AND a.old_path=c.avatar_path)
				WHERE EXISTS (SELECT 1 FROM attachment_migration a WHERE a.account_id=c.account_id AND a.old_path=c.avatar_path)`,
			`UPDATE attachment_migration AS a SET used=1 WHERE EXISTS (
				SELECT 1 FROM messages m JOIN conversations c ON m.conversation_id=c.id WHERE c.account_id=a.account_id
				AND m.role='attachment' AND a.old_path=json_extract(CASE WHEN json_valid(m.body) THEN m.body ELSE '{}' END,'$.path'))`,
			`UPDATE messages AS m SET body=json_set(body,'$.path',(SELECT a.new_path FROM attachment_migration a
				WHERE a.account_id=(SELECT c.account_id FROM conversations c WHERE c.id=m.conversation_id)
				AND a.old_path=json_extract(m.body,'$.path'))) WHERE m.role='attachment' AND json_valid(m.body) AND EXISTS (
				SELECT 1 FROM attachment_migration a JOIN conversations c ON c.account_id=a.account_id
				WHERE c.id=m.conversation_id AND a.old_path=json_extract(CASE WHEN json_valid(m.body) THEN m.body ELSE '{}' END,'$.path'))`,
			`INSERT INTO files.files (account_id,path,digest,mode,modified_at)
				SELECT account_id,new_path,digest,mode,modified_at FROM attachment_migration WHERE used=1`,
			`DELETE FROM files.special_legacy_paths`,
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	})
}
