package blob

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storagegrant"
)

const (
	ShareViewer = "viewer"
	ShareEditor = "editor"
)

type ShareEntry struct {
	ID, Name, OwnerID, OwnerName, Role string
	Scope                              Scope
	Directory                          bool
}

type ShareGrant struct {
	AccountID, Email, DisplayName, Role string
	CreatedAt, JoinedAt                 int64
}

type shareAccess struct {
	node  *ent.File
	grant *ent.StorageGrant
}

func storageID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, fs.ErrInvalid
	}
	return id, nil
}

func nodeIDString(id int64) string { return strconv.FormatInt(id, 10) }

func activeStorageAccount(ctx context.Context, client *ent.Client, actor string) error {
	active, err := client.Account.Query().Where(account.IDEQ(actor), account.DisabledEQ(false)).Exist(ctx)
	if err == nil && !active {
		return fs.ErrNotExist
	}
	return err
}

var privateWorkspacePaths = [...]string{
	"/.agents/projects",
	"/.agents/outputs",
	"/.agents/MEMORY.md",
}

// FilePathShareable reports whether an entry in the personal files tree may be shared.
func FilePathShareable(name string) bool {
	for _, private := range privateWorkspacePaths {
		if underPath(name, private) {
			return false
		}
	}
	return true
}

func shareableNode(node *ent.File, allowWiki bool) bool {
	switch Scope(node.Kind) {
	case Space:
		return FilePathShareable(string(node.Path))
	case SkillPacks, StickerPacks:
		return isPackNode(node)
	case Knowledge:
		return allowWiki && fs.FileMode(node.Mode).IsDir() && path.Dir(string(node.Path)) == "/"
	default:
		return false
	}
}

func loadShareNode(ctx context.Context, client *ent.Client, id int64, allowWiki bool) (*ent.File, error) {
	node, err := client.File.Get(ctx, id)
	if err != nil {
		return nil, fileError(err)
	}
	if !shareableNode(node, allowWiki) {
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
	node, err := loadShareNode(ctx, client, id, false)
	if err != nil {
		return shareAccess{}, err
	}
	grant, err := client.StorageGrant.Query().Where(storagegrant.NodeIDEQ(id), storagegrant.AccountIDEQ(actor),
		storagegrant.OwnerIDEQ(node.AccountID), storagegrant.JoinedAtGT(0)).Only(ctx)
	if err != nil {
		return shareAccess{}, fileError(err)
	}
	if edit && grant.Role != ShareEditor {
		return shareAccess{}, fs.ErrPermission
	}
	return shareAccess{node: node, grant: grant}, nil
}

func (s *Store) withShareOwner(ctx context.Context, actor, rawID string, run func(*ent.Tx, *ent.File) error) error {
	id, err := storageID(rawID)
	if err != nil {
		return err
	}
	return s.writeAccount(ctx, actor, true, func(tx *ent.Tx) error {
		node, err := ownedShareNode(ctx, tx.Client(), actor, id)
		if err != nil {
			return err
		}
		return run(tx, node)
	})
}

func ownedShareNode(ctx context.Context, client *ent.Client, actor string, id int64) (*ent.File, error) {
	if err := activeStorageAccount(ctx, client, actor); err != nil {
		return nil, err
	}
	node, err := client.File.Query().Where(file.IDEQ(id), file.AccountIDEQ(actor)).Only(ctx)
	if err != nil {
		return nil, fileError(err)
	}
	if !shareableNode(node, false) {
		return nil, fs.ErrPermission
	}
	return node, nil
}

func shareGrantView(row *ent.StorageGrant, person *ent.Account) ShareGrant {
	return ShareGrant{AccountID: row.AccountID, Email: person.Email, DisplayName: person.DisplayName,
		Role: row.Role, CreatedAt: row.CreatedAt, JoinedAt: row.JoinedAt}
}

func grantRole(role string) bool {
	return role == ShareViewer || role == ShareEditor
}

func (s *Store) ListMembers(ctx context.Context, actor, rawID string) ([]ShareGrant, error) {
	id, err := storageID(rawID)
	if err != nil {
		return nil, err
	}
	var result []ShareGrant
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		if _, err := ownedShareNode(ctx, tx.Client(), actor, id); err != nil {
			return err
		}
		rows, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(id), storagegrant.OwnerIDEQ(actor), storagegrant.JoinedAtGT(0)).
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
		return s.recordShareActivity(ctx, tx, node.ID, recipient)
	})
	return result, err
}

func (s *Store) RemoveMember(ctx context.Context, actor, rawID, recipient string) error {
	if actor == recipient {
		id, err := storageID(rawID)
		if err != nil {
			return err
		}
		owner, err := s.db.File.Query().Where(file.IDEQ(id)).Select(file.FieldAccountID).String(ctx)
		if err != nil {
			return fileError(err)
		}
		return s.writeAccount(ctx, owner, true, func(tx *ent.Tx) error {
			access, err := resolveShare(ctx, tx.Client(), actor, id, false)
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
		if err := BlockRemovedShareMember(ctx, tx, node.ID, node.AccountID, recipient); err != nil {
			return err
		}
	}
	return s.recordShareActivity(ctx, tx, node.ID, recipient)
}

func (s *Store) recipientShares(ctx context.Context, client *ent.Client, actor string) ([]*ent.StorageGrant, error) {
	if err := activeStorageAccount(ctx, client, actor); err != nil {
		return nil, err
	}
	return client.StorageGrant.Query().Where(storagegrant.AccountIDEQ(actor), storagegrant.JoinedAtGT(0)).
		WithOwner().Order(ent.Asc(storagegrant.FieldNodeID)).All(ctx)
}

func shareEntry(grant *ent.StorageGrant, node *ent.File) ShareEntry {
	kind := Scope(node.Kind)
	owner := grant.Edges.Owner
	ownerName := owner.DisplayName
	if kind.isPack() {
		ownerName = packOwnerName(owner)
	}
	return ShareEntry{ID: nodeIDString(node.ID), Name: strings.ToValidUTF8(path.Base(string(node.Path)), "\uFFFD"), Scope: kind,
		OwnerID: node.AccountID, OwnerName: ownerName, Directory: fs.FileMode(node.Mode).IsDir(),
		Role: grant.Role}
}

func (s *Store) ListShared(ctx context.Context, actor string) ([]ShareEntry, error) {
	var out []ShareEntry
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		rows, err := s.recipientShares(ctx, tx.Client(), actor)
		if err != nil {
			return err
		}
		for _, grant := range rows {
			node, err := loadShareNode(ctx, tx.Client(), grant.NodeID, false)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			out = append(out, shareEntry(grant, node))
		}
		return nil
	})
	return out, err
}
