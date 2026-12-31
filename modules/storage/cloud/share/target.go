package share

import (
	"context"
	"io/fs"
	"path"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/storagechange"
	"clara/ent/cloud/storagegrant"
	"clara/internal/selected/sharing/contract"
)

var Files = contract.Target{Summary: summary, Access: Access, Grant: Grant}

func summary(node *ent.File) (string, string, bool) {
	if node.LibraryHidden || node.MediaClass == "" && node.LibraryName != "" {
		return "", "", false
	}
	if node.MediaClass == "skill" {
		return node.LibraryName, node.MediaClass, true
	}
	kind := "file"
	if fs.FileMode(node.Mode).IsDir() {
		kind = "folder"
	}
	return strings.ToValidUTF8(path.Base(string(node.Path)), "\uFFFD"), kind, true
}

func Access(ctx context.Context, client *ent.Client, node *ent.File, actor string) (string, error) {
	role, err := client.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.OwnerIDEQ(node.AccountID), storagegrant.AccountIDEQ(actor), storagegrant.JoinedAtGT(0)).Select(storagegrant.FieldRole).String(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	return role, err
}

func Grant(ctx context.Context, tx *ent.Tx, node *ent.File, actor, role string, now int64) error {
	sequence, err := tx.StorageChange.Query().Where(storagechange.AccountIDEQ(node.AccountID), storagechange.ScopeEQ(node.Namespace)).Order(ent.Desc(storagechange.FieldID)).FirstID(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return err
	}
	err = tx.StorageGrant.Create().SetNodeID(node.ID).SetOwnerID(node.AccountID).SetAccountID(actor).SetRole(role).SetCreatedAt(now).SetJoinedAt(now).SetJoinedSequence(sequence).Exec(ctx)
	if ent.IsConstraintError(err) {
		return fs.ErrExist
	}
	return err
}
