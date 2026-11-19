package knowledge

import (
	"context"
	"io/fs"
	"net/mail"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/account"
	"clara-cloud/ent/wikimember"
	"clara-cloud/ent/wikispace"

	"clara-code/pkg/util/id"
	"entgo.io/ent/dialect/sql"
)

func (s *Service) ListSpaces(ctx context.Context, actor, cursor string) (SpaceList, error) {
	return s.listSpaces(ctx, actor, cursor, false)
}

func (s *Service) ListTrashedSpaces(ctx context.Context, actor, cursor string) (SpaceList, error) {
	return s.listSpaces(ctx, actor, cursor, true)
}

func (s *Service) listSpaces(ctx context.Context, actor, cursor string, trash bool) (SpaceList, error) {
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
				members := sql.Table(wikimember.Table)
				scope := sql.Select(members.C(wikimember.FieldSpaceID)).From(members).
					Where(sql.And(sql.EQ(members.C(wikimember.FieldAccountID), actor), sql.GT(members.C(wikimember.FieldJoinedAt), 0)))
				selector.Where(sql.In(selector.C(wikispace.FieldID), scope))
			}))
		}
		spaces, err := query.Order(ent.Asc(wikispace.FieldID)).Limit(pageSize + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(spaces) > pageSize {
			spaces = spaces[:pageSize]
			result.NextCursor = encodeCursor(key, spaces[pageSize-1].ID)
		}
		var owned, joined []string
		for _, space := range spaces {
			if space.OwnerID == actor {
				owned = append(owned, space.ID)
			} else {
				joined = append(joined, space.ID)
			}
		}
		roles := map[string]string{}
		if len(joined) > 0 {
			members, err := tx.WikiMember.Query().Where(wikimember.SpaceIDIn(joined...), wikimember.AccountIDEQ(actor), wikimember.JoinedAtGT(0)).
				Select(wikimember.FieldSpaceID, wikimember.FieldRole).All(ctx)
			if err != nil {
				return err
			}
			for _, member := range members {
				roles[member.SpaceID] = member.Role
			}
		}
		sharedOwned := map[string]bool{}
		if len(owned) > 0 {
			ids, err := joinedSpaceMembers(client).Where(wikimember.SpaceIDIn(owned...)).
				Unique(true).Select(wikimember.FieldSpaceID).Strings(ctx)
			if err != nil {
				return err
			}
			for _, id := range ids {
				sharedOwned[id] = true
			}
		}
		result.Spaces = make([]Space, 0, len(spaces))
		for _, space := range spaces {
			if space.OwnerID == actor {
				result.Spaces = append(result.Spaces, toSpace(space, RoleOwner, sharedOwned[space.ID]))
			} else if role := roles[space.ID]; role != "" {
				result.Spaces = append(result.Spaces, toSpace(space, role, true))
			}
		}
		return nil
	})
	return result, err
}

func joinedSpaceMembers(client *ent.Client) *ent.WikiMemberQuery {
	return client.WikiMember.Query().Where(wikimember.JoinedAtGT(0), wikimember.HasAccountWith(account.DisabledEQ(false)))
}

func spaceWithSharing(ctx context.Context, client *ent.Client, space *ent.WikiSpace, role string) (Space, error) {
	if role != RoleOwner {
		return toSpace(space, role, true), nil
	}
	shared, err := joinedSpaceMembers(client).Where(wikimember.SpaceIDEQ(space.ID)).Exist(ctx)
	if err != nil {
		return Space{}, err
	}
	return toSpace(space, role, shared), nil
}

func (s *Service) CreateSpace(ctx context.Context, actor, name, description string) (Space, error) {
	name, description, err := cleanLabels(name, description)
	if err != nil {
		return Space{}, err
	}
	var result Space
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		space, err := tx.WikiSpace.Create().SetID(id.New("space")).SetOwnerID(actor).SetName(name).
			SetDescription(description).SetCreatedAt(now).SetUpdatedAt(now).Save(ctx)
		if err == nil {
			result = toSpace(space, RoleOwner, false)
		}
		return normalizeError(err)
	})
	return result, err
}

func (s *Service) GetSpace(ctx context.Context, actor, spaceID string) (Space, error) {
	var result Space
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		space, role, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false)
		if err != nil {
			return err
		}
		result, err = spaceWithSharing(ctx, tx.Client(), space, role)
		return err
	})
	return result, err
}

func (s *Service) UpdateSpace(ctx context.Context, actor, spaceID, name, description string) (Space, error) {
	name, description, err := cleanLabels(name, description)
	if err != nil {
		return Space{}, err
	}
	var result Space
	err = s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		if err := requireOwner(ctx, tx.Client(), actor, spaceID, false); err != nil {
			return err
		}
		space, err := tx.WikiSpace.UpdateOneID(spaceID).SetName(name).SetDescription(description).
			SetUpdatedAt(time.Now().UnixMilli()).Save(ctx)
		if err != nil {
			return err
		}
		result, err = spaceWithSharing(ctx, tx.Client(), space, RoleOwner)
		return err
	})
	return result, err
}

func (s *Service) DeleteSpace(ctx context.Context, actor, spaceID string) error {
	return s.setDeletedSpace(ctx, actor, spaceID, true)
}

func (s *Service) RestoreSpace(ctx context.Context, actor, spaceID string) error {
	return s.setDeletedSpace(ctx, actor, spaceID, false)
}

func (s *Service) setDeletedSpace(ctx context.Context, actor, spaceID string, deleting bool) error {
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		if err := requireOwner(ctx, tx.Client(), actor, spaceID, !deleting); err != nil {
			return err
		}
		now := time.Now()
		update := tx.WikiSpace.UpdateOneID(spaceID).SetUpdatedAt(now.UnixMilli())
		if deleting {
			update.SetDeletedAt(now.UnixMilli())
		} else {
			update.Where(wikispace.DeletedAtGT(s.trashCutoff(now))).SetDeletedAt(0)
		}
		return update.Exec(ctx)
	})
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

func toMember(value *ent.WikiMember, person *ent.Account) Member {
	return Member{SpaceID: value.SpaceID, AccountID: value.AccountID, Role: value.Role, CreatedAt: value.CreatedAt,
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
		query := tx.WikiMember.Query().Where(wikimember.SpaceIDEQ(spaceID))
		if role != RoleOwner {
			query.Where(wikimember.JoinedAtGT(0))
		}
		rows, err := query.WithAccount().Order(ent.Asc(wikimember.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			value := toMember(row, row.Edges.Account)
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
		if err := requireOwner(ctx, tx.Client(), actor, spaceID, false); err != nil {
			return err
		}
		target, err := tx.Account.Query().Where(account.EmailEQ(email), account.DisabledEQ(false)).Only(ctx)
		if err != nil {
			return err
		}
		if target.ID == actor {
			return fs.ErrInvalid
		}
		value, err := tx.WikiMember.Query().Where(wikimember.SpaceIDEQ(spaceID), wikimember.AccountIDEQ(target.ID)).Only(ctx)
		if ent.IsNotFound(err) {
			value, err = tx.WikiMember.Create().SetID(id.New("wiki_member")).SetSpaceID(spaceID).SetAccountID(target.ID).
				SetRole(role).SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
		}
		if err != nil {
			return err
		}
		if value.Role != role {
			return fs.ErrExist
		}
		result = toMember(value, target)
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
		if err := requireOwner(ctx, tx.Client(), actor, spaceID, false); err != nil {
			return err
		}
		value, err := tx.WikiMember.Query().Where(wikimember.SpaceIDEQ(spaceID), wikimember.AccountIDEQ(accountID)).WithAccount().Only(ctx)
		if err != nil {
			return err
		}
		if err := tx.WikiMember.UpdateOneID(value.ID).SetRole(role).Exec(ctx); err != nil {
			return err
		}
		value.Role = role
		result = toMember(value, value.Edges.Account)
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
		_, err = tx.WikiMember.Delete().Where(wikimember.SpaceIDEQ(spaceID), wikimember.AccountIDEQ(accountID)).Exec(ctx)
		return err
	})
}

func (s *Service) ListInvitations(ctx context.Context, actor, cursor string) (InvitationList, error) {
	key := cursorKey("invites", actor)
	after, err := decodeCursor(key, cursor)
	if err != nil {
		return InvitationList{}, err
	}
	var result InvitationList
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		if err := AuthorizeAccount(ctx, tx.Client(), actor); err != nil {
			return err
		}
		rows, err := tx.WikiMember.Query().Where(wikimember.AccountIDEQ(actor), wikimember.JoinedAtEQ(0),
			wikimember.IDGT(after), wikimember.HasSpaceWith(wikispace.DeletedAtEQ(0))).
			WithSpace().WithAccount().Order(ent.Asc(wikimember.FieldID)).Limit(pageSize + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > pageSize {
			rows = rows[:pageSize]
			result.NextCursor = encodeCursor(key, rows[pageSize-1].ID)
		}
		result.Invitations = make([]Invitation, 0, len(rows))
		for _, row := range rows {
			result.Invitations = append(result.Invitations, Invitation{Space: toSpace(row.Edges.Space, row.Role, false), Member: toMember(row, row.Edges.Account)})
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
		row, err := tx.WikiMember.Query().Where(wikimember.SpaceIDEQ(spaceID), wikimember.AccountIDEQ(actor),
			wikimember.HasSpaceWith(wikispace.DeletedAtEQ(0))).Only(ctx)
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
			return tx.WikiMember.DeleteOneID(row.ID).Exec(ctx)
		}
		return tx.WikiMember.UpdateOneID(row.ID).SetJoinedAt(time.Now().UnixMilli()).Exec(ctx)
	})
}
