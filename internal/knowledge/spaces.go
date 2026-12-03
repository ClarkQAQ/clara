package knowledge

import (
	"context"
	"io/fs"
	"net/mail"
	"path"
	"strconv"
	"strings"
	"time"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/wikispace"

	"clara/internal/id"
	"entgo.io/ent/dialect/sql"
)

func (s *Service) ListSpaces(ctx context.Context, actor, cursor string) (SpaceList, error) {
	return s.listSpaces(ctx, actor, cursor, false, pageSize)
}

func (s *Service) ListTrashedSpaces(ctx context.Context, actor, cursor string) (SpaceList, error) {
	return s.listSpaces(ctx, actor, cursor, true, pageSize)
}

func (s *Service) BrowseSpaces(ctx context.Context, actor, cursor string, limit int) (SpaceList, error) {
	return s.listSpaces(ctx, actor, cursor, false, limit)
}

func (s *Service) listSpaces(ctx context.Context, actor, cursor string, trash bool, limit int) (SpaceList, error) {
	if limit <= 0 || limit > pageSize {
		return SpaceList{}, fs.ErrInvalid
	}
	scope := "spaces"
	if trash {
		scope = "trashed_spaces"
	}
	key := cursorKey(scope, actor)
	after, err := decodeCursor(key, cursor)
	if err != nil {
		return SpaceList{}, err
	}
	var result SpaceList
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		if err := AuthorizeAccount(ctx, client, actor); err != nil {
			return err
		}
		query := tx.WikiSpace.Query().Where(wikispace.IDGT(after))
		if trash {
			query.Where(wikispace.OwnerIDEQ(actor), wikispace.DeletedAtGT(s.trashCutoff(time.Now())))
		} else {
			query.Where(wikispace.DeletedAtEQ(0), wikispace.Or(wikispace.OwnerIDEQ(actor), func(selector *sql.Selector) {
				members := sql.Table(storagegrant.Table)
				scope := sql.Select(members.C(storagegrant.FieldNodeID)).From(members).
					Where(sql.And(sql.EQ(members.C(storagegrant.FieldAccountID), actor), sql.GT(members.C(storagegrant.FieldJoinedAt), 0)))
				selector.Where(sql.In(selector.C(wikispace.FieldStorageNodeID), scope))
			}))
		}
		spaces, err := query.Order(ent.Asc(wikispace.FieldID)).Limit(limit + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(spaces) > limit {
			spaces = spaces[:limit]
			result.NextCursor = encodeCursor(key, spaces[limit-1].ID)
		}
		var owned, joined []int64
		for _, space := range spaces {
			if space.OwnerID == actor {
				owned = append(owned, space.StorageNodeID)
			} else {
				joined = append(joined, space.StorageNodeID)
			}
		}
		roles := map[int64]string{}
		if len(joined) > 0 {
			members, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDIn(joined...), storagegrant.AccountIDEQ(actor), storagegrant.JoinedAtGT(0)).
				Select(storagegrant.FieldNodeID, storagegrant.FieldRole).All(ctx)
			if err != nil {
				return err
			}
			for _, member := range members {
				roles[member.NodeID] = member.Role
			}
		}
		sharedOwned := map[int64]bool{}
		if len(owned) > 0 {
			var ids []int64
			if err := joinedSpaceMembers(client).Where(storagegrant.NodeIDIn(owned...)).
				Unique(true).Select(storagegrant.FieldNodeID).Scan(ctx, &ids); err != nil {
				return err
			}
			for _, id := range ids {
				sharedOwned[id] = true
			}
		}
		result.Spaces = make([]Space, 0, len(spaces))
		for _, space := range spaces {
			if space.OwnerID == actor {
				result.Spaces = append(result.Spaces, toSpace(space, RoleOwner, sharedOwned[space.StorageNodeID]))
			} else if role := roles[space.StorageNodeID]; role != "" {
				result.Spaces = append(result.Spaces, toSpace(space, role, true))
			}
		}
		return nil
	})
	return result, err
}

func joinedSpaceMembers(client *ent.Client) *ent.StorageGrantQuery {
	return client.StorageGrant.Query().Where(storagegrant.JoinedAtGT(0), storagegrant.HasRecipientWith(account.DisabledEQ(false)))
}

func spaceWithSharing(ctx context.Context, client *ent.Client, space *ent.WikiSpace, role string) (Space, error) {
	if role != RoleOwner {
		return toSpace(space, role, true), nil
	}
	shared, err := joinedSpaceMembers(client).Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.OwnerIDEQ(space.OwnerID)).Exist(ctx)
	if err != nil {
		return Space{}, err
	}
	return toSpace(space, role, shared), nil
}

func (s *Service) CreateSpace(ctx context.Context, actor, name, description string) (Space, error) {
	var result Space
	err := s.Blobs.WriteKnowledge(ctx, actor, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		var err error
		result, err = s.createSpace(ctx, tx, writer, actor, "", name, description)
		return err
	})
	return result, normalizeError(err)
}

func (s *Service) createSpace(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, actor, spaceID, name, description string) (Space, error) {
	name, description, err := cleanLabels(name, description)
	if err != nil {
		return Space{}, err
	}
	if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
		return Space{}, err
	}
	now := time.Now().UnixMilli()
	if spaceID == "" {
		spaceID = id.New("space")
	}
	space, err := tx.WikiSpace.Create().SetID(spaceID).SetOwnerID(actor).SetName(name).
		SetDescription(description).SetCreatedAt(now).SetUpdatedAt(now).Save(ctx)
	if err != nil {
		return Space{}, normalizeError(err)
	}
	current := newOKF(spaceDocumentType, name, description, nil, "")
	raw, err := current.bytes()
	if err != nil {
		return Space{}, err
	}
	if err := writer.Write(spaceDocumentPath(spaceID), raw); err != nil {
		return Space{}, err
	}
	if err := syncDocumentMeta(writer, spaceDocumentPath(spaceID), &current); err != nil {
		return Space{}, err
	}
	if err := writer.Mkdir(path.Join("/", spaceID, pagesDirectory)); err != nil {
		return Space{}, err
	}
	node, err := spaceRootNode(ctx, tx.Client(), space)
	if err != nil {
		return Space{}, err
	}
	if err := tx.WikiSpace.UpdateOneID(space.ID).SetStorageNodeID(node).Exec(ctx); err != nil {
		return Space{}, err
	}
	space.StorageNodeID = node
	return toSpace(space, RoleOwner, false), nil
}

func (s *Service) GetSpace(ctx context.Context, actor, spaceID string) (Space, error) {
	var result Space
	var content blob.DownloadContent
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		space, role, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false)
		if err != nil {
			return err
		}
		result, err = spaceWithSharing(ctx, tx.Client(), space, role)
		if err != nil {
			return err
		}
		content, err = s.Blobs.KnowledgeContent(ctx, tx.Client(), space.OwnerID, spaceDocumentPath(spaceID))
		return err
	})
	if err != nil {
		return Space{}, err
	}
	raw, err := s.readContent(ctx, content)
	if err != nil {
		return Space{}, err
	}
	doc, err := parseOKF(raw, spaceDocumentType)
	if err != nil {
		return Space{}, err
	}
	result.Markdown = &doc.body
	return result, nil
}

func (s *Service) UpdateSpace(ctx context.Context, actor, spaceID, name, description string) (Space, error) {
	return s.UpdateSpaceVersion(ctx, actor, spaceID, name, description, nil)
}

func (s *Service) UpdateSpaceVersion(ctx context.Context, actor, spaceID, name, description string, base *int64) (Space, error) {
	return s.UpdateSpaceDocument(ctx, actor, spaceID, name, description, base, nil)
}

func (s *Service) UpdateSpaceDocument(ctx context.Context, actor, spaceID, name, description string, base *int64, markdown *string) (Space, error) {
	var result Space
	err := s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		var err error
		result, err = s.updateSpace(ctx, tx, writer, actor, spaceID, name, description, base, markdown)
		return err
	})
	return result, err
}

func (s *Service) updateSpace(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, actor, spaceID, name, description string, base *int64, markdown *string) (Space, error) {
	name, description, err := cleanLabels(name, description)
	if err != nil {
		return Space{}, err
	}
	if markdown != nil && base == nil {
		return Space{}, fs.ErrInvalid
	}
	if err := requireOwner(ctx, tx.Client(), actor, spaceID, false); err != nil {
		return Space{}, err
	}
	current, err := tx.WikiSpace.Get(ctx, spaceID)
	if err != nil {
		return Space{}, err
	}
	if base != nil && (*base < 0 || current.MetadataRevision != *base) {
		return Space{}, ErrConflict
	}
	raw, err := writer.Read(spaceDocumentPath(spaceID))
	if err != nil {
		return Space{}, err
	}
	doc, err := parseOKF(raw, spaceDocumentType)
	if err != nil {
		return Space{}, err
	}
	if markdown != nil && doc.body != *markdown {
		if err := cleanBody(*markdown, MaxMarkdownBytes); err != nil {
			return Space{}, err
		}
		if _, err := ParseEditorMarkdown(*markdown); err != nil {
			return Space{}, err
		}
		doc.body = *markdown
	}
	doc.setLabels(name, description, nil)
	raw, err = doc.bytes()
	if err != nil {
		return Space{}, err
	}
	if err := writer.Replace(spaceDocumentPath(spaceID), raw); err != nil {
		return Space{}, err
	}
	if err := syncDocumentMeta(writer, spaceDocumentPath(spaceID), &doc); err != nil {
		return Space{}, err
	}
	space, err := tx.WikiSpace.UpdateOneID(spaceID).SetName(name).SetDescription(description).
		AddMetadataRevision(1).SetUpdatedAt(time.Now().UnixMilli()).Save(ctx)
	if err != nil {
		return Space{}, err
	}
	result, err := spaceWithSharing(ctx, tx.Client(), space, RoleOwner)
	result.Markdown = &doc.body
	return result, err
}

func spaceDocumentPath(spaceID string) string {
	return path.Join("/", spaceID, spaceDocumentName)
}

func spaceRootNode(ctx context.Context, client *ent.Client, space *ent.WikiSpace) (int64, error) {
	return client.File.Query().Where(file.AccountIDEQ(space.OwnerID), file.KindEQ(string(blob.Knowledge)),
		file.PathEQ([]byte(path.Join("/", space.ID)))).OnlyID(ctx)
}

func (s *Service) DeleteSpace(ctx context.Context, actor, spaceID string) error {
	return s.setDeletedSpace(ctx, actor, spaceID, true)
}

func (s *Service) RestoreSpace(ctx context.Context, actor, spaceID string) error {
	return s.setDeletedSpace(ctx, actor, spaceID, false)
}

func (s *Service) setDeletedSpace(ctx context.Context, actor, spaceID string, deleting bool) error {
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		return s.setDeletedSpaceTx(ctx, tx, actor, spaceID, deleting)
	})
}

func (s *Service) setDeletedSpaceTx(ctx context.Context, tx *ent.Tx, actor, spaceID string, deleting bool) error {
	if err := requireOwner(ctx, tx.Client(), actor, spaceID, !deleting); err != nil {
		return err
	}
	now := time.Now()
	update := tx.WikiSpace.UpdateOneID(spaceID).SetUpdatedAt(now.UnixMilli()).AddMetadataRevision(1)
	if deleting {
		update.SetDeletedAt(now.UnixMilli())
	} else {
		update.Where(wikispace.DeletedAtGT(s.trashCutoff(now))).SetDeletedAt(0)
	}
	return update.Exec(ctx)
}

func requireOwner(ctx context.Context, client *ent.Client, actor, spaceID string, deleted bool) error {
	_, role, err := authorizedSpace(ctx, client, actor, spaceID, false, deleted)
	if err != nil {
		return err
	}
	if role != RoleOwner {
		return fs.ErrPermission
	}
	return nil
}

func validMemberRole(role string) bool {
	return role == RoleEditor || role == RoleViewer
}

func toMember(spaceID string, value *ent.StorageGrant, person *ent.Account) Member {
	return Member{SpaceID: spaceID, AccountID: value.AccountID, Role: value.Role, CreatedAt: value.CreatedAt,
		JoinedAt: value.JoinedAt, Email: person.Email, DisplayName: person.DisplayName}
}

func (s *Service) ListMembers(ctx context.Context, actor, spaceID string) ([]Member, error) {
	var result []Member
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		space, role, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false)
		if err != nil {
			return err
		}
		person, err := tx.Account.Get(ctx, space.OwnerID)
		if err != nil {
			return normalizeError(err)
		}
		result = []Member{{SpaceID: space.ID, AccountID: space.OwnerID, DisplayName: person.DisplayName,
			Role: RoleOwner, JoinedAt: space.CreatedAt, CreatedAt: space.CreatedAt}}
		if role == RoleOwner {
			result[0].Email = person.Email
		}
		query := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.OwnerIDEQ(space.OwnerID))
		if role != RoleOwner {
			query.Where(storagegrant.JoinedAtGT(0))
		}
		rows, err := query.WithRecipient().Order(ent.Asc(storagegrant.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			value := toMember(spaceID, row, row.Edges.Recipient)
			if role != RoleOwner && row.AccountID != actor {
				value.Email = ""
			}
			result = append(result, value)
		}
		return nil
	})
	return result, err
}

func (s *Service) InviteMember(ctx context.Context, actor, spaceID, email, role string) (Member, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || len(email) > 254 || !validMemberRole(role) {
		return Member{}, fs.ErrInvalid
	}
	var result Member
	err = s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		space, err := ownedSpace(ctx, tx.Client(), actor, spaceID)
		if err != nil {
			return err
		}
		target, err := tx.Account.Query().Where(account.EmailEQ(email), account.DisabledEQ(false)).Only(ctx)
		if err != nil {
			return err
		}
		if target.ID == actor {
			return fs.ErrInvalid
		}
		value, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.AccountIDEQ(target.ID)).Only(ctx)
		if ent.IsNotFound(err) {
			value, err = tx.StorageGrant.Create().SetNodeID(space.StorageNodeID).SetOwnerID(space.OwnerID).SetAccountID(target.ID).
				SetRole(role).SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
		}
		if err != nil {
			return err
		}
		if value.Role != role {
			return fs.ErrExist
		}
		result = toMember(spaceID, value, target)
		return nil
	})
	return result, err
}

func (s *Service) UpdateMember(ctx context.Context, actor, spaceID, accountID, role string) (Member, error) {
	if !validMemberRole(role) || accountID == actor {
		return Member{}, fs.ErrInvalid
	}
	var result Member
	err := s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		space, err := ownedSpace(ctx, tx.Client(), actor, spaceID)
		if err != nil {
			return err
		}
		value, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.AccountIDEQ(accountID)).WithRecipient().Only(ctx)
		if err != nil {
			return err
		}
		if err := tx.StorageGrant.UpdateOneID(value.ID).SetRole(role).Exec(ctx); err != nil {
			return err
		}
		value.Role = role
		result = toMember(spaceID, value, value.Edges.Recipient)
		return nil
	})
	return result, err
}

func (s *Service) RemoveMember(ctx context.Context, actor, spaceID, accountID string) error {
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		space, role, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false)
		if err != nil {
			return err
		}
		if accountID == space.OwnerID || (role != RoleOwner && accountID != actor) {
			return fs.ErrPermission
		}
		_, err = tx.StorageGrant.Delete().Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.AccountIDEQ(accountID)).Exec(ctx)
		return err
	})
}

func ownedSpace(ctx context.Context, client *ent.Client, actor, spaceID string) (*ent.WikiSpace, error) {
	space, role, err := authorizedSpace(ctx, client, actor, spaceID, false, false)
	if err == nil && role != RoleOwner {
		err = fs.ErrPermission
	}
	return space, err
}

func (s *Service) ListInvitations(ctx context.Context, actor, cursor string) (InvitationList, error) {
	key := cursorKey("storage-invites", actor)
	after, err := decodeCursor(key, cursor)
	if err != nil {
		return InvitationList{}, err
	}
	var afterID int
	if after != "" {
		afterID, err = strconv.Atoi(after)
		if err != nil || afterID < 1 {
			return InvitationList{}, fs.ErrInvalid
		}
	}
	var result InvitationList
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		rows, err := tx.StorageGrant.Query().Where(storagegrant.AccountIDEQ(actor), storagegrant.JoinedAtEQ(0), storagegrant.IDGT(afterID),
			func(selector *sql.Selector) {
				spaces := sql.Table(wikispace.Table)
				active := sql.Select(spaces.C(wikispace.FieldStorageNodeID)).From(spaces).Where(sql.EQ(spaces.C(wikispace.FieldDeletedAt), 0))
				selector.Where(sql.In(selector.C(storagegrant.FieldNodeID), active))
			}).WithRecipient().Order(ent.Asc(storagegrant.FieldID)).Limit(pageSize + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > pageSize {
			rows = rows[:pageSize]
			result.NextCursor = encodeCursor(key, strconv.Itoa(rows[pageSize-1].ID))
		}
		result.Invitations = make([]Invitation, 0, len(rows))
		for _, row := range rows {
			space, err := tx.WikiSpace.Query().Where(wikispace.StorageNodeIDEQ(row.NodeID), wikispace.OwnerIDEQ(row.OwnerID)).Only(ctx)
			if err != nil {
				return normalizeError(err)
			}
			result.Invitations = append(result.Invitations, Invitation{Space: toSpace(space, row.Role, false), Member: toMember(space.ID, row, row.Edges.Recipient)})
		}
		return nil
	})
	return result, err
}

func (s *Service) RespondInvitation(ctx context.Context, actor, spaceID string, accept bool) error {
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		space, err := tx.WikiSpace.Query().Where(wikispace.IDEQ(spaceID), wikispace.DeletedAtEQ(0)).Only(ctx)
		if err != nil {
			return err
		}
		row, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.AccountIDEQ(actor),
			storagegrant.OwnerIDEQ(space.OwnerID)).Only(ctx)
		if err != nil {
			return err
		}
		if row.JoinedAt > 0 {
			if accept {
				return nil
			}
			return fs.ErrInvalid
		}
		if !accept {
			return tx.StorageGrant.DeleteOneID(row.ID).Exec(ctx)
		}
		return tx.StorageGrant.UpdateOneID(row.ID).SetJoinedAt(time.Now().UnixMilli()).Exec(ctx)
	})
}
