package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/file"
	"clara/ent/cloud/storagegrant"
	"clara/internal/selected/account/cloud/profiles"
	"clara/internal/selected/sharing/cloud"
	"entgo.io/ent/dialect/sql"
)

const (
	ShareViewer = "viewer"
	ShareEditor = "editor"
)

type ShareEntry struct {
	ID, Name, OwnerID, OwnerName, Role, Kind string
	Scope                                    Scope
	Directory                                bool
}

type ShareGrant struct {
	AccountID, Email, DisplayName, Role string
	CreatedAt, JoinedAt                 int64
}

type shareAccess struct {
	node  *ent.File
	grant *ent.StorageGrant
}

func activeStorageAccount(ctx context.Context, client *ent.Client, actor string) error {
	active, err := client.Account.Query().Where(account.IDEQ(actor), account.DisabledEQ(false)).Exist(ctx)
	if err == nil && !active {
		return fs.ErrNotExist
	}
	return err
}

func shareableNode(node *ent.File) bool {
	return Scope(node.Namespace) == Space && !node.LibraryHidden && (node.MediaClass != "" || node.LibraryName == "")
}

func loadShareNode(ctx context.Context, client *ent.Client, id int64) (*ent.File, error) {
	node, err := client.File.Get(ctx, id)
	if err != nil {
		return nil, fileError(err)
	}
	if !shareableNode(node) {
		return nil, fs.ErrNotExist
	}
	if err := activeStorageAccount(ctx, client, node.AccountID); err != nil {
		return nil, err
	}
	return node, nil
}

func resolveShare(ctx context.Context, client *ent.Client, actor string, id int64, edit bool) (shareAccess, error) {
	if err := activeStorageAccount(ctx, client, actor); err != nil {
		return shareAccess{}, err
	}
	node, err := loadShareNode(ctx, client, id)
	if err != nil {
		return shareAccess{}, err
	}
	grant, err := client.StorageGrant.Query().Where(storagegrant.NodeIDEQ(id), storagegrant.AccountIDEQ(actor),
		storagegrant.OwnerIDEQ(node.AccountID), storagegrant.JoinedAtGT(0)).Only(ctx)
	if err != nil {
		return shareAccess{}, fileError(err)
	}
	if edit && grant.Role != ShareEditor {
		var parents [][]byte
		for dir := path.Dir(string(node.Path)); dir != "/"; dir = path.Dir(dir) {
			parents = append(parents, []byte(dir))
		}
		if len(parents) == 0 {
			return shareAccess{}, fs.ErrPermission
		}
		inherited, err := client.StorageGrant.Query().Where(storagegrant.OwnerIDEQ(node.AccountID), storagegrant.AccountIDEQ(actor), storagegrant.JoinedAtGT(0), storagegrant.RoleEQ(ShareEditor), func(q *sql.Selector) {
			folder := sql.Dialect(q.Dialect()).Table(file.Table)
			ids := sql.Dialect(q.Dialect()).Select(folder.C(file.FieldID)).From(folder).Where(sql.And(sql.EQ(folder.C(file.FieldAccountID), node.AccountID), sql.EQ(folder.C(file.FieldNamespace), node.Namespace), sql.EQ(folder.C(file.FieldMediaClass), "folder"), sql.EQ(folder.C(file.FieldLibraryHidden), false)))
			file.PathIn(parents...)(ids)
			q.Where(sql.In(q.C(storagegrant.FieldNodeID), ids))
		}).Exist(ctx)
		if err != nil {
			return shareAccess{}, err
		}
		if !inherited {
			return shareAccess{}, fs.ErrPermission
		}
	}
	return shareAccess{node: node, grant: grant}, nil
}

func resolveShareFile(ctx context.Context, client *ent.Client, actor, rawID string, edit bool) (shareAccess, error) {
	id, err := ResolveFileID(ctx, client, rawID)
	if err != nil {
		return shareAccess{}, err
	}
	return resolveShare(ctx, client, actor, id, edit)
}

func (s *Store) withShareOwner(ctx context.Context, actor, rawID string, run func(*ent.Tx, *ent.File) error) error {
	return s.writeAccount(ctx, actor, true, func(tx *ent.Tx) error {
		node, err := ownedShareNode(ctx, tx.Client(), actor, rawID)
		if err != nil {
			return err
		}
		return run(tx, node)
	})
}

func ownedShareNode(ctx context.Context, client *ent.Client, actor, id string) (*ent.File, error) {
	if !ValidFileID(id) {
		return nil, fs.ErrInvalid
	}
	if err := activeStorageAccount(ctx, client, actor); err != nil {
		return nil, err
	}
	node, err := client.File.Query().Where(file.PublicIDEQ(id), file.AccountIDEQ(actor)).Only(ctx)
	if err != nil {
		return nil, fileError(err)
	}
	if !shareableNode(node) {
		return nil, fs.ErrPermission
	}
	return node, nil
}

func shareGrantView(row *ent.StorageGrant, person *ent.Account) ShareGrant {
	return ShareGrant{AccountID: row.AccountID, Email: person.Email, DisplayName: profiles.EffectiveDisplayName(person),
		Role: row.Role, CreatedAt: row.CreatedAt, JoinedAt: row.JoinedAt}
}

func grantRole(role string) bool {
	return role == ShareViewer || role == ShareEditor
}

func (s *Store) ListMembers(ctx context.Context, actor, rawID string) ([]ShareGrant, error) {
	var result []ShareGrant
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		node, err := ownedShareNode(ctx, tx.Client(), actor, rawID)
		if err != nil {
			return err
		}
		rows, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.OwnerIDEQ(actor), storagegrant.JoinedAtGT(0)).
			WithRecipient().Order(ent.Asc(storagegrant.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			result = append(result, shareGrantView(row, row.Edges.Recipient))
		}
		return nil
	})
	return result, err
}

func (s *Store) UpdateMember(ctx context.Context, actor, rawID, recipient, role string) (ShareGrant, error) {
	var result ShareGrant
	err := s.withShareOwner(ctx, actor, rawID, func(tx *ent.Tx, node *ent.File) error {
		if !grantRole(role) {
			return fs.ErrInvalid
		}
		row, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.OwnerIDEQ(actor), storagegrant.AccountIDEQ(recipient),
			storagegrant.JoinedAtGT(0)).WithRecipient().Only(ctx)
		if err != nil {
			return fileError(err)
		}
		if err := row.Update().SetRole(role).Exec(ctx); err != nil {
			return err
		}
		row.Role = role
		result = shareGrantView(row, row.Edges.Recipient)
		return s.recordShareActivity(ctx, tx, node.ID, node.PublicID, recipient)
	})
	return result, err
}

func (s *Store) RemoveMember(ctx context.Context, actor, rawID, recipient string) error {
	if actor == recipient {
		if !ValidFileID(rawID) {
			return fs.ErrInvalid
		}
		node, err := s.db.File.Query().Where(file.PublicIDEQ(rawID)).Select(file.FieldID, file.FieldAccountID).Only(ctx)
		if err != nil {
			return fileError(err)
		}
		return s.writeAccount(ctx, node.AccountID, true, func(tx *ent.Tx) error {
			access, err := resolveShare(ctx, tx.Client(), actor, node.ID, false)
			if err != nil {
				return err
			}
			return s.deleteGrant(ctx, tx, access.node, recipient, false)
		})
	}
	return s.withShareOwner(ctx, actor, rawID, func(tx *ent.Tx, node *ent.File) error {
		return s.deleteGrant(ctx, tx, node, recipient, true)
	})
}

func (s *Store) deleteGrant(ctx context.Context, tx *ent.Tx, node *ent.File, recipient string, removedByOwner bool) error {
	row, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.OwnerIDEQ(node.AccountID), storagegrant.AccountIDEQ(recipient),
		storagegrant.JoinedAtGT(0)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := tx.StorageGrant.DeleteOneID(row.ID).Exec(ctx); err != nil {
		return err
	}
	if removedByOwner {
		if err := sharing.BlockRemovedShareMember(ctx, tx, node.ID, node.AccountID, recipient); err != nil {
			return err
		}
	}
	return s.recordShareActivity(ctx, tx, node.ID, node.PublicID, recipient)
}

func (s *Store) recipientShares(ctx context.Context, client *ent.Client, actor string) ([]*ent.StorageGrant, error) {
	if err := activeStorageAccount(ctx, client, actor); err != nil {
		return nil, err
	}
	return client.StorageGrant.Query().Where(storagegrant.AccountIDEQ(actor), storagegrant.JoinedAtGT(0)).
		WithOwner().Order(ent.Asc(storagegrant.FieldNodeID)).All(ctx)
}

func shareEntry(grant *ent.StorageGrant, node *ent.File) ShareEntry {
	kind := Scope(node.Namespace)
	ownerName := profiles.EffectiveDisplayName(grant.Edges.Owner)
	return ShareEntry{Kind: node.MediaClass, ID: node.PublicID, Name: strings.ToValidUTF8(path.Base(string(node.Path)), "\uFFFD"), Scope: kind,
		OwnerID: node.AccountID, OwnerName: ownerName, Directory: fs.FileMode(node.Mode).IsDir(),
		Role: grant.Role}
}

func (s *Store) eachSharedNode(ctx context.Context, actor string, visit func(shareAccess)) error {
	return s.db.Read(ctx, func(tx *ent.Tx) error {
		rows, err := s.recipientShares(ctx, tx.Client(), actor)
		if err != nil {
			return err
		}
		for _, grant := range rows {
			node, err := loadShareNode(ctx, tx.Client(), grant.NodeID)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			visit(shareAccess{node: node, grant: grant})
		}
		return nil
	})
}

func (s *Store) ListShared(ctx context.Context, actor string) ([]ShareEntry, error) {
	var out []ShareEntry
	err := s.eachSharedNode(ctx, actor, func(item shareAccess) {
		out = append(out, shareEntry(item.grant, item.node))
	})
	return out, err
}
