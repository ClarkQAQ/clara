package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/db/ent"
	entaccount "clara/internal/db/ent/account"
	bo "clara/internal/db/ent/billingorder"
	"clara/internal/db/ent/billingreservation"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/logingrant"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/session"
	"clara/internal/db/ent/wikispace"
	"clara/internal/db/entstore"
)

func (s Service) Edit(ctx context.Context, actor audit.Actor, input Edit) (*ent.Account, error) {
	var email string
	var err error
	if strings.TrimSpace(input.Email) != "" {
		email, err = normalizeEmail(input.Email)
		if err != nil {
			return nil, err
		}
	}
	var displayName *string
	if input.DisplayName != nil {
		name, err := normalizeDisplayName(*input.DisplayName)
		if err != nil {
			return nil, err
		}
		displayName = &name
	}
	var hash string
	if input.Password != "" {
		hash, err = passwordHash(ctx, input.Password)
		if err != nil {
			return nil, err
		}
	}
	var value *ent.Account
	err = s.write(ctx, func(tx *ent.Tx) error {
		current, err := s.DB.LockAccount(ctx, tx, input.ID)
		if err != nil {
			return err
		}
		if err := protectEnt(ctx, tx, actor, current, input.Admin, input.Enabled); err != nil {
			return err
		}
		update := tx.Account.UpdateOneID(input.ID).SetAdmin(input.Admin).
			SetDisabled(!input.Enabled).SetNillableDisplayName(displayName)
		if email == "" {
			if current.Email != "" || hash != "" {
				return ErrCredentials
			}
		} else {
			inUse, err := tx.Account.Query().Where(entaccount.EmailEqualFold(email), entaccount.IDNEQ(input.ID)).Exist(ctx)
			if err != nil {
				return err
			}
			if inUse {
				return ErrEmailInUse
			}
			update.SetEmail(email)
		}
		if hash != "" {
			update.SetPasswordHash(hash)
		}
		value, err = update.Save(ctx)
		if err != nil {
			return err
		}
		if !input.Enabled || hash != "" {
			if _, err := tx.Session.Delete().Where(session.AccountIDEQ(input.ID)).Exec(ctx); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, actor, "account.update", input.ID,
			entSnapshot(current), entSnapshot(value), map[string]bool{"password_reset": hash != ""})
	})
	if err != nil {
		return nil, err
	}
	return value.Unwrap(), nil
}

func protectEnt(ctx context.Context, tx *ent.Tx, actor audit.Actor, value *ent.Account, admin, enabled bool) error {
	if admin && enabled {
		return nil
	}
	if value.ID == actor.Identity {
		return ErrProtected
	}
	return protectLastAdministrator(ctx, tx, value)
}

func protectLastAdministrator(ctx context.Context, tx *ent.Tx, value *ent.Account) error {
	if !value.Admin || value.Disabled {
		return nil
	}
	otherAdmin, err := tx.Account.Query().Where(entaccount.AdminEQ(true), entaccount.DisabledEQ(false), entaccount.IDNEQ(value.ID)).Exist(ctx)
	if err != nil {
		return err
	}
	if !otherAdmin {
		return ErrProtected
	}
	return nil
}

var ErrUnsettledPayments = apperror.New("billing_payments_pending", "Payments or refunds are still pending. Try again once they have settled.")

func (s Service) deleteWhenSettled(ctx context.Context, id string, remove func(*ent.Tx) error) error {
	err := s.write(ctx, remove)
	if !errors.Is(err, ErrUnsettledPayments) || s.SettlePayments == nil {
		return err
	}
	// Never wait on a payment network while holding account or installation locks.
	if err := s.SettlePayments(ctx, id); err != nil {
		return ErrUnsettledPayments
	}
	return s.write(ctx, remove)
}

func (s Service) Delete(ctx context.Context, actor audit.Actor, accountID string) error {
	return s.deleteWhenSettled(ctx, accountID, func(tx *ent.Tx) error {
		value, err := s.DB.LockAccount(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if err := protectEnt(ctx, tx, actor, value, false, false); err != nil {
			return err
		}
		return s.deleteAccount(ctx, tx, actor, value)
	})
}

func (s Service) deleteAccount(ctx context.Context, tx *ent.Tx, actor audit.Actor, value *ent.Account) error {
	accountID := value.ID
	busy, err := tx.Run.Query().Where(run.StateIn(run.StateQueued, run.StateRunning),
		run.HasConversationWith(conversation.AccountIDEQ(accountID))).Exist(ctx)
	if err != nil {
		return err
	}
	if busy {
		return ErrBusy
	}
	pendingBilling, err := tx.BillingReservation.Query().Where(billingreservation.AccountIDEQ(accountID)).Exist(ctx)
	if err != nil {
		return err
	}
	if pendingBilling {
		return ErrBusy
	}
	hasSpaces, err := tx.WikiSpace.Query().Where(wikispace.OwnerIDEQ(accountID), wikispace.DeletedAtEQ(0)).Exist(ctx)
	if err != nil {
		return err
	}
	if hasSpaces {
		return ErrOwnsKnowledgeSpace
	}
	pending, err := tx.BillingOrder.Query().Where(bo.AccountIDEQ(accountID), bo.Or(bo.PaymentOpenEQ(true), bo.StateIn("pending", "processing", "scheduled"), bo.RefundStateEQ("pending"))).Exist(ctx)
	if err != nil {
		return err
	}
	if pending {
		return ErrUnsettledPayments
	}
	if err := audit.Record(ctx, tx, actor, "account.delete", accountID, entSnapshot(value), nil, nil); err != nil {
		return err
	}
	ids, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(accountID)).IDs(ctx)
	if err != nil {
		return err
	}
	if err := entstore.DeleteConversationDeliveries(ctx, tx, ids...); err != nil {
		return err
	}
	if err := revokeAccountSessions(ctx, tx, accountID); err != nil {
		return err
	}
	if err := tx.Account.DeleteOneID(accountID).Exec(ctx); err != nil {
		return err
	}
	for _, conversationID := range ids {
		s.DB.NotifyTimelineAfterCommit(tx, conversationID)
	}
	s.DB.NotifyAccountActivityAfterCommit(tx, accountID)
	return nil
}

func (s Service) Grant(ctx context.Context, authorization, targetID string) (string, int64, error) {
	source := sessionDigest(authorization)
	if err := s.checkSessionAdmission(ctx, source); err != nil {
		return "", 0, err
	}
	token, err := randomToken()
	if err != nil {
		return "", 0, err
	}
	var expires int64
	err = s.write(ctx, func(tx *ent.Tx) error {
		actor, _, err := entAdminSession(ctx, tx, source)
		if err != nil {
			return err
		}
		target, err := tx.Account.Get(ctx, targetID)
		if err != nil {
			return err
		}
		if target.Disabled {
			return ErrInactive
		}
		expires = time.Now().Add(5 * time.Minute).UnixMilli()
		if err := tx.LoginGrant.Create().SetID(digest(token)).SetSourceSession(source).
			SetTargetID(targetID).SetExpiresAt(expires).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.login_link.create", targetID, nil, nil, map[string]int64{"expires_at": expires})
	})
	if err != nil {
		return "", 0, err
	}
	return token, expires, nil
}

func (s Service) Redeem(ctx context.Context, grant string) (*ent.Account, string, error) {
	if len(grant) != 64 {
		return nil, "", ErrCredentials
	}
	grantID := digest(grant)
	prior, err := s.DB.LoginGrant.Query().Where(logingrant.IDEQ(grantID), logingrant.ExpiresAtGT(time.Now().UnixMilli())).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, "", ErrCredentials
	}
	if err != nil {
		return nil, "", err
	}
	if err := s.checkSessionAdmission(ctx, prior.SourceSession); err != nil {
		return nil, "", err
	}
	token, err := randomToken()
	if err != nil {
		return nil, "", err
	}
	var value *ent.Account
	err = s.write(ctx, func(tx *ent.Tx) error {
		now := time.Now()
		row, err := tx.LoginGrant.Query().Where(logingrant.IDEQ(grantID), logingrant.SourceSessionEQ(prior.SourceSession), logingrant.ExpiresAtGT(now.UnixMilli())).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		actor, login, err := entAdminSession(ctx, tx, row.SourceSession)
		if err != nil {
			return err
		}
		value, err = tx.Account.Get(ctx, row.TargetID)
		if err != nil {
			return err
		}
		if value.Disabled {
			return ErrCredentials
		}
		if err := tx.LoginGrant.DeleteOneID(row.ID).Exec(ctx); err != nil {
			return err
		}
		origin := actor.Origin
		if origin == "" {
			origin = actor.Identity
		}
		if err := tx.Session.Create().SetID(digest(token)).SetAccountID(value.ID).
			SetSignedInAt(now.UnixMilli()).SetOriginID(origin).SetNostrPubkey(login.NostrPubkey).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.login_link.redeem", value.ID, nil, nil, nil)
	})
	if err != nil {
		return nil, "", err
	}
	return value.Unwrap(), token, nil
}

func entAdminSession(ctx context.Context, tx *ent.Tx, tokenDigest string) (audit.Actor, *ent.Session, error) {
	row, err := tx.Session.Query().Where(session.IDEQ(tokenDigest), session.DesktopEQ(false),
		session.HasAccountWith(entaccount.AdminEQ(true), entaccount.DisabledEQ(false))).Only(ctx)
	if ent.IsNotFound(err) {
		return audit.Actor{}, nil, ErrCredentials
	}
	if err != nil {
		return audit.Actor{}, nil, err
	}
	return audit.Actor{Origin: row.OriginID, Identity: row.AccountID}, row, nil
}

var ErrProtected = apperror.New("account_protected", "The current account or last active administrator cannot be changed")
var ErrOwnsKnowledgeSpace = apperror.New("account_owns_knowledge_space", "Transfer or remove the knowledge spaces owned by this account first")
var ErrInactive = apperror.New("account_inactive", "The target account is disabled")
var ErrDisplayName = apperror.New("display_name_invalid", "The display name must contain at most 80 characters and no control characters")
var ErrBusy = apperror.New("account_busy", "The account has queued or active tasks or model requests")

type Edit struct {
	ID, Email, Password string
	DisplayName         *string
	Admin, Enabled      bool
}
