package blob

import (
	"context"
	"io/fs"
	"path"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/file"

	"entgo.io/ent/dialect/sql"
)

const DefaultChatFolder = "/对话文件"

// ChatFolder resolves an account-owned folder without creating it on a settings read.
func ChatFolder(ctx context.Context, client *ent.Client, account, id string) (*ent.File, error) {
	if id == "root" {
		return &ent.File{PublicID: id, Path: []byte("/")}, nil
	}
	q := client.File.Query().Where(file.AccountIDEQ(account), file.NamespaceEQ(string(Space)),
		file.LibraryHiddenEQ(false), file.MediaClassEQ("folder"))
	if id == "" {
		q.Where(filePath(DefaultChatFolder))
	} else {
		q.Where(file.PublicIDEQ(id))
	}
	row, err := q.Select(file.FieldID, file.FieldPublicID, file.FieldPath).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return row, err
}

// The caller holds the account lock. Bind even the default directory by ID
// so the first rename or move keeps all subsequent attachments together.
func (s *Store) chatFolder(ctx context.Context, tx *ent.Tx, account string) (*ent.File, error) {
	pref, err := tx.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).
		Select(accountpreference.FieldChatFolderID).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if pref != nil && pref.ChatFolderID != "" {
		folder, err := ChatFolder(ctx, tx.Client(), account, pref.ChatFolderID)
		if err != nil || folder != nil {
			return folder, err
		}
	}
	folder, err := ChatFolder(ctx, tx.Client(), account, "")
	if err != nil {
		return nil, err
	}
	if folder == nil {
		name, err := uniqueChatName(ctx, tx, account, "/", 0, path.Base(DefaultChatFolder), 0)
		if err != nil {
			return nil, err
		}
		if err := s.createDirectory(ctx, tx, account, name, 0755); err != nil {
			return nil, err
		}
		folder, err = s.nodes(tx.Client(), account).Where(filePath(name)).Only(ctx)
		if err != nil {
			return nil, err
		}
	}
	err = tx.AccountPreference.Create().SetAccountID(account).SetChatFolderID(folder.PublicID).
		OnConflictColumns(accountpreference.FieldAccountID).UpdateChatFolderID().Exec(ctx)
	return folder, err
}

func (s *Store) chatLocation(ctx context.Context, tx *ent.Tx, account, name string, exclude int64) (string, error) {
	folder, err := s.chatFolder(ctx, tx, account)
	if err != nil {
		return "", err
	}
	return uniqueChatName(ctx, tx, account, string(folder.Path), folder.ID, name, exclude)
}

func resetDeletedChatFolder(ctx context.Context, tx *ent.Tx, account string, root *ent.File) error {
	if !fs.FileMode(root.Mode).IsDir() {
		return nil
	}
	return tx.AccountPreference.Update().Where(accountpreference.AccountIDEQ(account), func(sel *sql.Selector) {
		d := sql.Dialect(sel.Dialect())
		f := d.Table(file.Table)
		removed := d.Select(f.C(file.FieldPublicID)).From(f).Where(sql.And(
			sql.EQ(f.C(file.FieldAccountID), account), sql.EQ(f.C(file.FieldNamespace), string(Space))))
		pathTree(string(root.Path))(removed)
		sel.Where(sql.In(sel.C(accountpreference.FieldChatFolderID), removed))
	}).SetChatFolderID("").AddChatFolderVersion(1).Exec(ctx)
}
