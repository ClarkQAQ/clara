package auth

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/internal/selected/audit/cloud"
)

func normalizeDisplayName(displayName string) (string, error) {
	name := strings.TrimSpace(displayName)
	if utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrDisplayName
	}
	return name, nil
}

func (s Service) UpdateAccountName(ctx context.Context, authorization, displayName string) (*ent.Account, error) {
	sessionID := sessionDigest(authorization)
	if err := s.checkSessionAdmission(ctx, sessionID); err != nil {
		return nil, err
	}
	name, err := normalizeDisplayName(displayName)
	if err != nil {
		return nil, err
	}
	var updated *ent.Account
	err = s.write(ctx, func(tx *ent.Tx) error {
		current, login, err := findSecuritySession(ctx, tx.Client(), sessionID)
		if err != nil {
			return err
		}
		if current.DisplayName == name {
			updated = current
			return nil
		}
		updated, err = tx.Account.UpdateOneID(current.ID).SetDisplayName(name).Save(ctx)
		if err != nil {
			return err
		}
		actor := audit.Actor{Origin: login.OriginID, Identity: current.ID}
		return audit.Record(ctx, tx, actor, "account.profile.update", current.ID, nil, nil, nil)
	})
	if err != nil {
		return nil, err
	}
	return updated.Unwrap(), nil
}

func (s Service) DeleteOwnAccount(ctx context.Context, authorization string) error {
	account, _, err := s.securitySession(ctx, nil, authorization, true)
	if err != nil {
		return err
	}
	return s.deleteWhenSettled(ctx, account.ID, func(tx *ent.Tx) error {
		owner, _, err := s.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		owner, err = s.DB.LockAccount(ctx, tx, owner.ID)
		if err != nil {
			return err
		}
		if err := protectLastAdministrator(ctx, tx, owner); err != nil {
			return err
		}
		return s.deleteAccount(ctx, tx, audit.Actor{Identity: owner.ID}, owner)
	})
}
