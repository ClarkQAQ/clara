package entstore

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/assetchange"
	"clara/internal/db/ent/channeldelivery"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/delegation"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/queueoperation"
	"clara/internal/db/ent/residentevent"
	"clara/internal/db/ent/storagechange"
	"clara/internal/db/ent/submission"
	"clara/internal/db/ent/trashfile"
	"clara/internal/id"
)

const fileIDMigrationBatch = 200

type legacyFileIDs struct {
	migration string
	existing  map[int64]string
}

func (ids legacyFileIDs) publicID(node int64) string {
	if publicID := ids.existing[node]; publicID != "" {
		return publicID
	}
	return id.Derive("libfile", ids.migration, strconv.FormatInt(node, 10))
}

func (s *Store) migrateFilePublicIDs(ctx context.Context) error {
	ctx = WithoutDebugLogging(ctx)
	return s.Write(ctx, func(tx *ent.Tx) error {
		if err := s.LockInstallation(ctx, tx); err != nil {
			return err
		}
		current, err := tx.Installation.Get(ctx, installationID)
		if err != nil || current.FilePublicIdsMigrated {
			return err
		}
		ids := legacyFileIDs{migration: id.New("file_migration"), existing: make(map[int64]string)}
		if err := ids.loadExisting(ctx, tx); err != nil {
			return err
		}
		if err := ids.backfillIdentities(ctx, tx); err != nil {
			return err
		}
		if err := ids.migrateWorkspaceDirectories(ctx, tx); err != nil {
			return err
		}
		if err := ids.migrateMessages(ctx, tx); err != nil {
			return err
		}
		if err := ids.migrateFileQueues(ctx, tx); err != nil {
			return err
		}
		if err := ids.migrateDelegations(ctx, tx); err != nil {
			return err
		}
		return tx.Installation.UpdateOneID(installationID).SetFilePublicIdsMigrated(true).Exec(ctx)
	})
}

func visitFileIDMigrationRows[K comparable, Row any](fetch func(K) ([]*Row, error), visit func(*Row) (K, error)) error {
	var after K
	for {
		rows, err := fetch(after)
		if err != nil {
			return err
		}
		for _, row := range rows {
			after, err = visit(row)
			if err != nil {
				return err
			}
		}
		if len(rows) < fileIDMigrationBatch {
			return nil
		}
	}
}

func (ids legacyFileIDs) loadExisting(ctx context.Context, tx *ent.Tx) error {
	files, err := tx.File.Query().Where(file.PublicIDNEQ("")).Select(file.FieldID, file.FieldPublicID).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range files {
		ids.existing[row.ID] = row.PublicID
	}
	trash, err := tx.TrashFile.Query().Where(trashfile.NodeIDGT(0), trashfile.PublicIDNEQ("")).
		Select(trashfile.FieldNodeID, trashfile.FieldPublicID).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range trash {
		if ids.existing[row.NodeID] == "" {
			ids.existing[row.NodeID] = row.PublicID
		}
	}
	changes, err := tx.StorageChange.Query().Where(storagechange.NodeIDGT(0), storagechange.PublicIDNEQ("")).
		Select(storagechange.FieldNodeID, storagechange.FieldPublicID).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range changes {
		if ids.existing[row.NodeID] == "" {
			ids.existing[row.NodeID] = row.PublicID
		}
	}
	assets, err := tx.AssetChange.Query().Where(assetchange.PublicIDNEQ("")).
		Select(assetchange.FieldResourceID, assetchange.FieldPublicID).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range assets {
		if ids.existing[row.ResourceID] == "" {
			ids.existing[row.ResourceID] = row.PublicID
		}
	}
	return nil
}

func (ids legacyFileIDs) backfillIdentities(ctx context.Context, tx *ent.Tx) error {
	if err := visitFileIDMigrationRows(func(after int64) ([]*ent.File, error) {
		return tx.File.Query().Where(file.IDGT(after), file.Or(file.PublicIDIsNil(), file.PublicIDEQ(""))).
			Order(ent.Asc(file.FieldID)).Limit(fileIDMigrationBatch).Select(file.FieldID).All(ctx)
	}, func(row *ent.File) (int64, error) {
		return row.ID, tx.File.UpdateOneID(row.ID).SetPublicID(ids.publicID(row.ID)).Exec(ctx)
	}); err != nil {
		return err
	}
	if err := visitFileIDMigrationRows(func(after int64) ([]*ent.TrashFile, error) {
		return tx.TrashFile.Query().Where(trashfile.IDGT(after), trashfile.NodeIDGT(0), trashfile.PublicIDEQ("")).
			Order(ent.Asc(trashfile.FieldID)).Limit(fileIDMigrationBatch).Select(trashfile.FieldID, trashfile.FieldNodeID).All(ctx)
	}, func(row *ent.TrashFile) (int64, error) {
		return row.ID, tx.TrashFile.UpdateOneID(row.ID).SetPublicID(ids.publicID(row.NodeID)).Exec(ctx)
	}); err != nil {
		return err
	}
	if err := visitFileIDMigrationRows(func(after int64) ([]*ent.StorageChange, error) {
		return tx.StorageChange.Query().Where(storagechange.IDGT(after), storagechange.NodeIDGT(0), storagechange.PublicIDEQ("")).
			Order(ent.Asc(storagechange.FieldID)).Limit(fileIDMigrationBatch).Select(storagechange.FieldID, storagechange.FieldNodeID).All(ctx)
	}, func(row *ent.StorageChange) (int64, error) {
		return row.ID, tx.StorageChange.UpdateOneID(row.ID).SetPublicID(ids.publicID(row.NodeID)).Exec(ctx)
	}); err != nil {
		return err
	}
	return visitFileIDMigrationRows(func(after int64) ([]*ent.AssetChange, error) {
		return tx.AssetChange.Query().Where(assetchange.IDGT(after), assetchange.PublicIDEQ("")).
			Order(ent.Asc(assetchange.FieldID)).Limit(fileIDMigrationBatch).Select(assetchange.FieldID, assetchange.FieldResourceID).All(ctx)
	}, func(row *ent.AssetChange) (int64, error) {
		return row.ID, tx.AssetChange.UpdateOneID(row.ID).SetPublicID(ids.publicID(row.ResourceID)).Exec(ctx)
	})
}

func (ids legacyFileIDs) migrateWorkspaceDirectories(ctx context.Context, tx *ent.Tx) error {
	return visitFileIDMigrationRows(func(after string) ([]*ent.Conversation, error) {
		return tx.Conversation.Query().Where(conversation.IDGT(after),
			conversation.Or(conversation.CwdContains("/mnt/files/"), conversation.CwdContains("/mnt/shared/"))).
			Order(ent.Asc(conversation.FieldID)).Limit(fileIDMigrationBatch).
			Select(conversation.FieldID, conversation.FieldCwd).All(ctx)
	}, func(row *ent.Conversation) (string, error) {
		if cwd := ids.rewritePath(row.Cwd); cwd != "" {
			return row.ID, tx.Conversation.UpdateOneID(row.ID).SetCwd(cwd).Exec(ctx)
		}
		return row.ID, nil
	})
}

func (ids legacyFileIDs) migrateMessages(ctx context.Context, tx *ent.Tx) error {
	return visitFileIDMigrationRows(func(after int64) ([]*ent.Message, error) {
		return tx.Message.Query().Where(message.IDGT(after)).
			Order(ent.Asc(message.FieldID)).Limit(fileIDMigrationBatch).
			Select(message.FieldID, message.FieldRole, message.FieldBody, message.FieldAttachment, message.FieldAttachments, message.FieldCallback).All(ctx)
	}, func(row *ent.Message) (int64, error) {
		attachment := ids.rewriteAttachment(row.Attachment)
		attachments := ids.rewriteAttachments(row.Attachments)
		callback := ids.rewriteAttachmentContainer(json.RawMessage(row.Callback))
		var body json.RawMessage
		if row.Role == "attachment" {
			body = ids.rewriteAttachment(json.RawMessage(row.Body))
		}
		if attachment == nil && attachments == nil && body == nil && callback == nil {
			return row.ID, nil
		}
		update := tx.Message.UpdateOneID(row.ID)
		if attachment != nil {
			update.SetAttachment(attachment)
		}
		if attachments != nil {
			update.SetAttachments(attachments)
		}
		if body != nil {
			update.SetBody(string(body))
		}
		if callback != nil {
			update.SetCallback(string(callback))
		}
		return row.ID, update.Exec(ctx)
	})
}

func (ids legacyFileIDs) migrateFileQueues(ctx context.Context, tx *ent.Tx) error {
	if err := visitFileIDMigrationRows(func(after int64) ([]*ent.Submission, error) {
		return tx.Submission.Query().Where(submission.IDGT(after)).
			Order(ent.Asc(submission.FieldID)).Limit(fileIDMigrationBatch).
			Select(submission.FieldID, submission.FieldAttachments).All(ctx)
	}, func(row *ent.Submission) (int64, error) {
		if saved := ids.rewriteAttachments(row.Attachments); saved != nil {
			return row.ID, tx.Submission.UpdateOneID(row.ID).SetAttachments(saved).Exec(ctx)
		}
		return row.ID, nil
	}); err != nil {
		return err
	}
	if err := visitFileIDMigrationRows(func(after int64) ([]*ent.QueueOperation, error) {
		return tx.QueueOperation.Query().Where(queueoperation.IDGT(after)).
			Order(ent.Asc(queueoperation.FieldID)).Limit(fileIDMigrationBatch).
			Select(queueoperation.FieldID, queueoperation.FieldResult).All(ctx)
	}, func(row *ent.QueueOperation) (int64, error) {
		if saved := ids.rewriteQueueResult(json.RawMessage(row.Result)); saved != nil {
			return row.ID, tx.QueueOperation.UpdateOneID(row.ID).SetResult(string(saved)).Exec(ctx)
		}
		return row.ID, nil
	}); err != nil {
		return err
	}
	return visitFileIDMigrationRows(func(after string) ([]*ent.ChannelDelivery, error) {
		return tx.ChannelDelivery.Query().Where(channeldelivery.IDGT(after)).
			Order(ent.Asc(channeldelivery.FieldID)).Limit(fileIDMigrationBatch).
			Select(channeldelivery.FieldID, channeldelivery.FieldFiles).All(ctx)
	}, func(row *ent.ChannelDelivery) (string, error) {
		if saved := ids.rewriteAttachments(row.Files); saved != nil {
			return row.ID, tx.ChannelDelivery.UpdateOneID(row.ID).SetFiles(saved).Exec(ctx)
		}
		return row.ID, nil
	})
}

func (ids legacyFileIDs) migrateDelegations(ctx context.Context, tx *ent.Tx) error {
	if err := visitFileIDMigrationRows(func(after string) ([]*ent.Delegation, error) {
		return tx.Delegation.Query().Where(delegation.IDGT(after), delegation.ResultNEQ("")).
			Order(ent.Asc(delegation.FieldID)).Limit(fileIDMigrationBatch).
			Select(delegation.FieldID, delegation.FieldResult).All(ctx)
	}, func(row *ent.Delegation) (string, error) {
		if saved := ids.rewriteAttachmentContainer(json.RawMessage(row.Result)); saved != nil {
			return row.ID, tx.Delegation.UpdateOneID(row.ID).SetResult(string(saved)).Exec(ctx)
		}
		return row.ID, nil
	}); err != nil {
		return err
	}
	return visitFileIDMigrationRows(func(after int64) ([]*ent.ResidentEvent, error) {
		return tx.ResidentEvent.Query().Where(residentevent.IDGT(after), residentevent.KindEQ("delegation")).
			Order(ent.Asc(residentevent.FieldID)).Limit(fileIDMigrationBatch).
			Select(residentevent.FieldID, residentevent.FieldBody).All(ctx)
	}, func(row *ent.ResidentEvent) (int64, error) {
		if saved := ids.rewriteAttachmentContainer(json.RawMessage(row.Body)); saved != nil {
			return row.ID, tx.ResidentEvent.UpdateOneID(row.ID).SetBody(string(saved)).Exec(ctx)
		}
		return row.ID, nil
	})
}

func (ids legacyFileIDs) rewritePath(name string) string {
	prefix := ""
	if path, local := strings.CutPrefix(name, "local://"); local {
		name, prefix = path, "local://"
	}
	for _, root := range []string{"/mnt/files/", "/mnt/shared/"} {
		relative, ok := strings.CutPrefix(name, root)
		if !ok {
			continue
		}
		node, suffix, nested := strings.Cut(relative, "/")
		number, err := strconv.ParseInt(node, 10, 64)
		if err != nil || number <= 0 || strconv.FormatInt(number, 10) != node {
			return ""
		}
		if nested {
			suffix = "/" + suffix
		}
		return prefix + root + ids.publicID(number) + suffix
	}
	return ""
}

type migrationJSONObject map[string]json.RawMessage

func rewriteMigrationObject(raw json.RawMessage, rewrite func(migrationJSONObject) bool) json.RawMessage {
	var fields migrationJSONObject
	if json.Unmarshal(raw, &fields) != nil || !rewrite(fields) {
		return nil
	}
	// The object contains only successfully decoded raw values and rewritten JSON.
	result, _ := json.Marshal(fields)
	return result
}

func rewriteMigrationArray(raw json.RawMessage, rewrite func(json.RawMessage) json.RawMessage) json.RawMessage {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	changed := false
	for i, entry := range entries {
		if updated := rewrite(entry); updated != nil {
			entries[i], changed = updated, true
		}
	}
	if !changed {
		return nil
	}
	result, _ := json.Marshal(entries)
	return result
}

func (ids legacyFileIDs) rewriteAttachment(raw json.RawMessage) json.RawMessage {
	return rewriteMigrationObject(raw, func(fields migrationJSONObject) bool {
		changed := false
		for key, value := range fields {
			switch strings.ToLower(key) {
			case "path", "source_path", "legacy_path":
				var path string
				if json.Unmarshal(value, &path) != nil {
					continue
				}
				if updated := ids.rewritePath(path); updated != "" {
					fields[key], _ = json.Marshal(updated)
					changed = true
				}
			}
		}
		return changed
	})
}

func (ids legacyFileIDs) rewriteAttachments(raw json.RawMessage) json.RawMessage {
	return rewriteMigrationArray(raw, ids.rewriteAttachment)
}

func (ids legacyFileIDs) rewriteAttachmentContainer(raw json.RawMessage) json.RawMessage {
	return rewriteMigrationObject(raw, func(fields migrationJSONObject) bool {
		updated := ids.rewriteAttachments(fields["attachments"])
		if updated == nil {
			return false
		}
		fields["attachments"] = updated
		return true
	})
}

func (ids legacyFileIDs) rewriteQueueResult(raw json.RawMessage) json.RawMessage {
	return rewriteMigrationObject(raw, func(fields migrationJSONObject) bool {
		queue := rewriteMigrationObject(fields["Queue"], func(queue migrationJSONObject) bool {
			updated := rewriteMigrationArray(queue["messages"], ids.rewriteAttachmentContainer)
			if updated == nil {
				return false
			}
			queue["messages"] = updated
			return true
		})
		withdrawn := ids.rewriteAttachmentContainer(fields["Withdrawn"])
		if queue != nil {
			fields["Queue"] = queue
		}
		if withdrawn != nil {
			fields["Withdrawn"] = withdrawn
		}
		return queue != nil || withdrawn != nil
	})
}
