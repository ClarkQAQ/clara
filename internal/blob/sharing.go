package blob

import (
	"context"
	"errors"
	"io/fs"
	"net/mail"
	"path"
	"strconv"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storagechange"
	"clara/internal/db/ent/storagegrant"
)

const (
	ShareViewer               = "viewer"
	ShareEditor               = "editor"
	sharedSkillSnapshot Scope = "shared_skill_snapshot"
)

type ShareEntry struct {
	ID, Name, OwnerID, OwnerName, Role string
	Scope                              Scope
	Directory                          bool
	Version, EnabledVersion            string
}

type ShareGrant struct {
	AccountID, Email, DisplayName, Role string
	CreatedAt, JoinedAt                 int64
}

type ShareInvitation struct {
	Entry ShareEntry
	Grant ShareGrant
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
	case Skills:
		return fs.FileMode(node.Mode).IsDir() && path.Dir(string(node.Path)) == "/"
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

func grantRole(node *ent.File, role string) bool {
	return role == ShareViewer || Scope(node.Kind) != Skills && role == ShareEditor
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
		rows, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(id), storagegrant.OwnerIDEQ(actor)).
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

func (s *Store) InviteMember(ctx context.Context, actor, rawID, email, role string) (ShareGrant, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 {
		return ShareGrant{}, fs.ErrInvalid
	}
	var result ShareGrant
	err = s.withShareOwner(ctx, actor, rawID, func(tx *ent.Tx, node *ent.File) error {
		if !grantRole(node, role) {
			return fs.ErrInvalid
		}
		person, err := tx.Account.Query().Where(account.EmailEQ(email), account.DisabledEQ(false)).Only(ctx)
		if err != nil {
			return fileError(err)
		}
		if person.ID == actor {
			return fs.ErrInvalid
		}
		row, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.AccountIDEQ(person.ID)).Only(ctx)
		if ent.IsNotFound(err) {
			row, err = tx.StorageGrant.Create().SetNodeID(node.ID).SetOwnerID(actor).SetAccountID(person.ID).
				SetRole(role).SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
		}
		if err != nil {
			return fileError(err)
		}
		if row.Role != role {
			return fs.ErrExist
		}
		result = shareGrantView(row, person)
		return s.recordShareActivity(ctx, tx, node.ID, person.ID)
	})
	return result, err
}

func (s *Store) UpdateMember(ctx context.Context, actor, rawID, recipient, role string) (ShareGrant, error) {
	var result ShareGrant
	err := s.withShareOwner(ctx, actor, rawID, func(tx *ent.Tx, node *ent.File) error {
		if !grantRole(node, role) {
			return fs.ErrInvalid
		}
		row, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.AccountIDEQ(recipient)).WithRecipient().Only(ctx)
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
		return s.respondToShare(ctx, actor, rawID, false, true)
	}
	return s.withShareOwner(ctx, actor, rawID, func(tx *ent.Tx, node *ent.File) error {
		return s.deleteGrant(ctx, tx, node, recipient)
	})
}

func (s *Store) deleteGrant(ctx context.Context, tx *ent.Tx, node *ent.File, recipient string) error {
	row, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(node.ID), storagegrant.AccountIDEQ(recipient)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := tx.StorageGrant.DeleteOneID(row.ID).Exec(ctx); err != nil {
		return err
	}
	if err := s.releaseSkillVersion(ctx, tx, row, row.SkillVersion); err != nil {
		return err
	}
	return s.recordShareActivity(ctx, tx, node.ID, recipient)
}

func (s *Store) RespondToInvite(ctx context.Context, actor, rawID string, accept bool) error {
	return s.respondToShare(ctx, actor, rawID, accept, false)
}

func (s *Store) respondToShare(ctx context.Context, actor, rawID string, accept, leave bool) error {
	id, err := storageID(rawID)
	if err != nil {
		return err
	}
	owner, err := s.db.File.Query().Where(file.IDEQ(id)).Select(file.FieldAccountID).String(ctx)
	if err != nil {
		return fileError(err)
	}
	return s.writeAccount(ctx, owner, true, func(tx *ent.Tx) error {
		if err := activeStorageAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		node, err := loadShareNode(ctx, tx.Client(), id, false)
		if err != nil {
			return err
		}
		row, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(id), storagegrant.AccountIDEQ(actor), storagegrant.OwnerIDEQ(owner)).Only(ctx)
		if err != nil {
			return fileError(err)
		}
		if row.JoinedAt > 0 && !leave {
			if accept {
				return nil
			}
			return fs.ErrInvalid
		}
		if !accept {
			return s.deleteGrant(ctx, tx, node, actor)
		}
		sequence, err := tx.StorageChange.Query().Where(storagechange.AccountIDEQ(owner), storagechange.ScopeEQ(node.Kind)).
			Order(ent.Desc(storagechange.FieldID)).FirstID(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if err := row.Update().SetJoinedAt(time.Now().UnixMilli()).SetJoinedSequence(sequence).Exec(ctx); err != nil {
			return err
		}
		return s.recordShareActivity(ctx, tx, node.ID, actor)
	})
}

func (s *Store) recipientShares(ctx context.Context, client *ent.Client, actor string, joined bool) ([]*ent.StorageGrant, error) {
	if err := activeStorageAccount(ctx, client, actor); err != nil {
		return nil, err
	}
	status := storagegrant.JoinedAtEQ(0)
	if joined {
		status = storagegrant.JoinedAtGT(0)
	}
	return client.StorageGrant.Query().Where(storagegrant.AccountIDEQ(actor), status).
		WithOwner().WithRecipient().Order(ent.Asc(storagegrant.FieldNodeID)).All(ctx)
}

func (s *Store) shareEntry(ctx context.Context, client *ent.Client, grant *ent.StorageGrant, node *ent.File) (ShareEntry, error) {
	entry := ShareEntry{ID: strconv.FormatInt(node.ID, 10), Name: path.Base(string(node.Path)), Scope: Scope(node.Kind),
		OwnerID: node.AccountID, OwnerName: grant.Edges.Owner.DisplayName, Directory: fs.FileMode(node.Mode).IsDir(),
		Role: grant.Role, EnabledVersion: grant.SkillVersion}
	if entry.Scope == Skills {
		files, err := s.Scope(Skills).readTreeEntries(ctx, client, node.AccountID, string(node.Path), MaxTreeEntries)
		if err != nil {
			return ShareEntry{}, err
		}
		entry.Version = versionFor(files)
	}
	return entry, nil
}

func (s *Store) listShares(ctx context.Context, actor string, joined bool) ([]ShareInvitation, error) {
	var out []ShareInvitation
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		rows, err := s.recipientShares(ctx, tx.Client(), actor, joined)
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
			entry, err := s.shareEntry(ctx, tx.Client(), grant, node)
			if err != nil {
				return err
			}
			out = append(out, ShareInvitation{Entry: entry, Grant: shareGrantView(grant, grant.Edges.Recipient)})
		}
		return nil
	})
	return out, err
}

func (s *Store) ListShared(ctx context.Context, actor string) ([]ShareEntry, error) {
	rows, err := s.listShares(ctx, actor, true)
	entries := make([]ShareEntry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, row.Entry)
	}
	return entries, err
}

func (s *Store) ListInvitations(ctx context.Context, actor string) ([]ShareInvitation, error) {
	return s.listShares(ctx, actor, false)
}
