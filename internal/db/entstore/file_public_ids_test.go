package entstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/storagechange"
	"clara/internal/db/ent/submission"
	"clara/internal/testutil/postgresfixture"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"go.jetify.com/typeid"
)

func TestInitializeMigratesFilePublicIDs(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkFileIDUpgrade(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { checkFileIDUpgrade(t, postgresfixture.DSN(t)) })
}

const (
	oldLocalPath    = "/mnt/files/21/folder/文档.txt"
	oldSharedCwd    = "local:///mnt/shared/37/sub"
	oldSharedPath   = oldSharedCwd + "/file.txt"
	oldAttachment   = `{"path":"` + oldLocalPath + `","source_path":"` + oldSharedPath + `","legacy_path":"/mnt/conversation/legacy/file.txt","extra":{"path":"` + oldLocalPath + `"}}`
	oldCallback     = `{"answer":"` + oldLocalPath + `","attachments":[` + oldAttachment + `]}`
	oldQueue        = `{"Queue":{"messages":[` + oldCallback + `]},"Withdrawn":` + oldCallback + `}`
	oldFileSequence = 100
)

func checkFileIDUpgrade(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	config := Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
	before, err := InitializeServer(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = before.Close() })
	if err := before.Write(ctx, func(tx *ent.Tx) error { return seedFileIDUpgrade(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}
	removeFileIDColumns(t, config)

	var previousIDs [2]string
	for round := range 2 {
		store, err := InitializeServer(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		if store.Dialect() == dialect.SQLite {
			checkSQLiteFileSequences(t, config)
		}
		live := store.File.GetX(ctx, 21)
		trashed := store.TrashFile.Query().OnlyX(ctx)
		ids := [2]string{live.PublicID, trashed.PublicID}
		if round > 0 && ids != previousIDs {
			t.Fatalf("restarting after migration changed file IDs from %v to %v", previousIDs, ids)
		}
		previousIDs = ids
		for _, value := range ids {
			parsed, err := typeid.FromString(value)
			if err != nil || parsed.Prefix() != "libfile" || parsed.UUIDBytes()[6]>>4 != 8 {
				t.Fatalf("backfilled file ID %q is not a derived libfile TypeID", value)
			}
		}
		changes := store.StorageChange.Query().Order(ent.Asc(storagechange.FieldID)).AllX(ctx)
		if len(changes) != 2 || changes[0].PublicID != live.PublicID || changes[1].PublicID != trashed.PublicID || live.PublicID == trashed.PublicID {
			t.Fatalf("inconsistent live and deleted file IDs: live %q, trash %q, changes %v", live.PublicID, trashed.PublicID, changes)
		}
		if event := store.AssetChange.Query().OnlyX(ctx); event.PublicID != trashed.PublicID {
			t.Fatalf("pack event retained identity %q, want %q", event.PublicID, trashed.PublicID)
		}
		record := store.Message.GetX(ctx, 51)
		if record.Body != oldLocalPath || !store.Installation.GetX(ctx, installationID).FilePublicIdsMigrated {
			t.Fatalf("migration changed message text or failed to mark completion: %v", record)
		}
		newPath := "/mnt/files/" + live.PublicID + "/folder/文档.txt"
		newCwd := "local:///mnt/shared/" + trashed.PublicID + "/sub"
		if cwd := store.Conversation.GetX(ctx, "chat").Cwd; cwd != newCwd {
			t.Fatalf("conversation workspace migrated to %q, want %q", cwd, newCwd)
		}
		newSource := newCwd + "/file.txt"
		wantAttachment := strings.NewReplacer(
			`"path":"`+oldLocalPath+`","source_path":"`+oldSharedPath+`"`,
			`"path":"`+newPath+`","source_path":"`+newSource+`"`,
		).Replace(oldAttachment)
		wantAttachments := "[" + wantAttachment + "]"
		wantCallback := strings.Replace(oldCallback, oldAttachment, wantAttachment, 1)
		for name, payload := range map[string][2]string{
			"message attachment":  {string(record.Attachment), wantAttachment},
			"message attachments": {string(record.Attachments), wantAttachments},
			"legacy attachment":   {store.Message.GetX(ctx, 52).Body, wantAttachment},
			"submission":          {string(store.Submission.Query().OnlyX(ctx).Attachments), wantAttachments},
			"channel delivery":    {string(store.ChannelDelivery.Query().OnlyX(ctx).Files), wantAttachments},
			"message callback":    {record.Callback, wantCallback},
			"delegation result":   {store.Delegation.Query().OnlyX(ctx).Result, wantCallback},
			"resident callback":   {store.ResidentEvent.Query().OnlyX(ctx).Body, wantCallback},
			"queue operation":     {store.QueueOperation.Query().OnlyX(ctx).Result, strings.ReplaceAll(oldQueue, oldAttachment, wantAttachment)},
		} {
			var got, want any
			if json.Unmarshal([]byte(payload[0]), &got) != nil || json.Unmarshal([]byte(payload[1]), &want) != nil ||
				!reflect.DeepEqual(got, want) {
				t.Fatalf("%s migration = %s, want %s", name, payload[0], payload[1])
			}
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func seedFileIDUpgrade(ctx context.Context, tx *ent.Tx) error {
	if err := tx.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("fixture").SetCreatedAt(1).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Conversation.Create().SetID("chat").SetAccountID("owner").SetTitle("Conversation").
		SetKind(conversation.KindOrdinary).SetCwd(oldSharedCwd).SetUpdatedAt(1).Exec(ctx); err != nil {
		return err
	}
	if err := tx.File.Create().SetID(21).SetAccountID("owner").SetPath([]byte("/folder")).
		SetMode(0o775).SetModifiedAt(1).Exec(ctx); err != nil {
		return err
	}
	if err := tx.TrashItem.Create().SetID("trash").SetAccountID("owner").SetKind("files").SetPath("/old").
		SetDirectory(true).SetSize(1).SetDeletedAt(2).SetExpiresAt(3).Exec(ctx); err != nil {
		return err
	}
	if err := tx.TrashFile.Create().SetItemID("trash").SetNodeID(37).SetPath([]byte("/old")).
		SetMode(0o775).SetModifiedAt(1).Exec(ctx); err != nil {
		return err
	}
	for _, node := range []int64{21, 37} {
		if err := tx.StorageChange.Create().SetNodeID(node).SetAccountID("owner").SetScope("files").
			SetOperation("delete").SetPath([]byte("/old")).SetCreatedAt(2).Exec(ctx); err != nil {
			return err
		}
	}
	if err := tx.AssetChange.Create().SetOwnerID("owner").SetResourceID(37).SetKind("skill_pack").
		SetActorID("owner").SetActorName("Owner").SetOperation("delete").SetPaths([]string{"/old"}).
		SetPreviousPaths([]string{}).SetCreatedAt(2).Exec(ctx); err != nil {
		return err
	}
	oldAttachments := json.RawMessage("[" + oldAttachment + "]")
	if err := tx.Message.Create().SetID(51).SetKey("message").SetConversationID("chat").SetTurnID("turn").
		SetRole("callback").SetBody(oldLocalPath).SetCreatedAt(1).SetAttachment(json.RawMessage(oldAttachment)).
		SetAttachments(oldAttachments).SetCallback(oldCallback).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Message.Create().SetID(52).SetKey("legacy").SetConversationID("chat").SetTurnID("turn").
		SetRole("attachment").SetBody(oldAttachment).SetCreatedAt(1).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Submission.Create().SetKey("submission").SetConversationID("chat").SetBody("Queued").
		SetMode(submission.ModeQueue).SetStatus(submission.StatusQueued).SetCreatedAt(1).SetAttachments(oldAttachments).Exec(ctx); err != nil {
		return err
	}
	if err := tx.ChannelDelivery.Create().SetID("delivery").SetTurnID("turn").SetBindingID("binding").SetBody("Sending").
		SetCredential([]byte("fixture")).SetReplyKey("").SetFiles(oldAttachments).SetSequence(1).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Delegation.Create().SetID("delegate").SetSourceAgentID("chat").SetSourceRunID("run").SetCallID("call").
		SetRequestHash("hash").SetTargetID("target").SetTargetTitle("Target").SetMessageID("message").
		SetResult(oldCallback).SetCreatedAt(1).Exec(ctx); err != nil {
		return err
	}
	resident, err := tx.ResidentAgent.Create().SetAccountID("owner").SetConversationID("chat").Save(ctx)
	if err != nil {
		return err
	}
	if err := tx.ResidentEvent.Create().SetKey("callback").SetAgentID(resident.ID).SetRunID("run").
		SetKind("delegation").SetBody(oldCallback).SetCreatedAt(1).Exec(ctx); err != nil {
		return err
	}
	return tx.QueueOperation.Create().SetConversationID("chat").SetRequestID("request").SetFingerprint("hash").SetResult(oldQueue).Exec(ctx)
}

func removeFileIDColumns(t *testing.T, config Config) {
	t.Helper()
	ctx := t.Context()
	backend, pool, err := connect(config.DataRoot, config.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if backend == dialect.SQLite {
		// A deleted row once occupied a higher ID than the retained fixtures.
		if _, err := pool.ExecContext(ctx, `UPDATE sqlite_sequence SET seq = ?
			WHERE name IN ('files', 'trash_files', 'storage_changes', 'asset_changes')`, oldFileSequence); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"files", "trash_files", "storage_changes", "asset_changes"} {
		if backend == dialect.SQLite {
			removeSQLitePublicIDIndexes(t, pool, table)
		}
		if _, err := pool.ExecContext(ctx, "ALTER TABLE "+table+" DROP COLUMN public_id"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.ExecContext(ctx, "ALTER TABLE installations DROP COLUMN file_public_ids_migrated"); err != nil {
		t.Fatal(err)
	}
}

func checkSQLiteFileSequences(t *testing.T, config Config) {
	t.Helper()
	ctx := t.Context()
	backend, pool, err := connect(config.DataRoot, config.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	sequences, err := readSQLiteFileSequences(ctx, entsql.OpenDB(backend, pool))
	if err != nil {
		t.Fatal(err)
	}
	if len(sequences) != 4 {
		t.Fatalf("missing retained SQLite sequences: %v", sequences)
	}
	for _, sequence := range sequences {
		if sequence.Seq != oldFileSequence {
			t.Fatalf("migration reset %s sequence to %d, want %d", sequence.Name, sequence.Seq, oldFileSequence)
		}
	}
}

func removeSQLitePublicIDIndexes(t *testing.T, pool *sql.DB, table string) {
	t.Helper()
	ctx := t.Context()
	rows, err := pool.QueryContext(ctx, `SELECT il.name FROM pragma_index_list(?) AS il
		INNER JOIN pragma_index_info(il.name) AS ii WHERE ii.name = 'public_id'`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var indexes []string
	for rows.Next() {
		var index string
		if err := rows.Scan(&index); err != nil {
			t.Fatal(err)
		}
		indexes = append(indexes, index)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, index := range indexes {
		if _, err := pool.ExecContext(ctx, `DROP INDEX "`+strings.ReplaceAll(index, `"`, `""`)+`"`); err != nil {
			t.Fatal(err)
		}
	}
}
