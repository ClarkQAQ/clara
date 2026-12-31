package auth

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/oidcidentity"
	"clara/internal/apperror"
	"clara/internal/selected/audit/cloud"
)

var (
	ErrOIDCInUse         = apperror.New("oidc_account_in_use", "This external identity is linked to another account")
	ErrOIDCAlreadyLinked = apperror.New("oidc_already_linked", "This provider is already linked to the account")
)

func (s Service) oidcLogin(ctx context.Context, issuer string, claims oidcClaims, timezone string, clients ...SessionClient) (string, SignInResult, error) {
	var accountID string
	var result SignInResult
	err := s.writeAccountCreation(ctx, func(tx *ent.Tx) (string, error) {
		var createdID string
		binding, err := tx.OIDCIdentity.Query().Where(oidcidentity.IssuerEQ(issuer),
			oidcidentity.SubjectEQ(claims.Subject)).Only(ctx)
		switch {
		case ent.IsNotFound(err):
			email, err := normalizeEmail(claims.Email)
			if !claims.Verified || err != nil {
				return "", ErrCredentials
			}
			value, err := s.createAccountInTx(ctx, tx, timezone, accountCredentials{email: email})
			if errors.Is(err, ErrEmailInUse) {
				return "", ErrCredentials
			}
			if err != nil {
				return "", err
			}
			accountID = value.ID
			createdID = value.ID
			binding, err = tx.OIDCIdentity.Create().SetIssuer(issuer).SetSubject(claims.Subject).SetAccountID(accountID).Save(ctx)
			if err != nil {
				return "", err
			}
		case err != nil:
			return "", err
		default:
			value, err := s.DB.LockAccount(ctx, tx, binding.AccountID)
			if ent.IsNotFound(err) {
				return "", ErrCredentials
			}
			if err != nil {
				return "", err
			}
			if value.Disabled {
				return "", ErrCredentials
			}
			accountID = value.ID
		}
		result, err = s.signIn(ctx, tx, accountID, firstSessionClient(clients), oidcFactor, strconv.FormatInt(binding.ID, 10))
		return createdID, err
	})
	if err != nil {
		return "", SignInResult{}, err
	}
	return accountID, result, nil
}

func (o *OIDC) BeginLink(ctx context.Context, authorization, provider, origin string) (string, *http.Cookie, error) {
	return o.beginAccountFlow(ctx, authorization, provider, origin, oidcLink)
}

func (o *OIDC) BeginReauth(ctx context.Context, authorization, provider, origin string) (string, *http.Cookie, error) {
	return o.beginAccountFlow(ctx, authorization, provider, origin, oidcReauth)
}

func (o *OIDC) beginAccountFlow(ctx context.Context, authorization, provider, origin string, purpose oidcPurpose) (string, *http.Cookie, error) {
	if o == nil {
		return "", nil, ErrOIDCProvider
	}
	value, row, err := o.auth.securitySession(ctx, nil, authorization, purpose == oidcLink)
	if err != nil {
		return "", nil, err
	}
	item, exists := o.providers[provider]
	if !exists {
		return "", nil, ErrOIDCProvider
	}
	if purpose == oidcReauth {
		linked, err := o.auth.DB.OIDCIdentity.Query().Where(oidcidentity.AccountIDEQ(value.ID),
			oidcidentity.IssuerEQ(item.issuer)).Exist(ctx)
		if err != nil {
			return "", nil, err
		}
		if !linked {
			return "", nil, ErrOIDCProvider
		}
	}
	return o.begin(ctx, item, attempt{origin: origin, purpose: purpose, accountID: value.ID, sessionID: row.ID})
}

func (o *OIDC) finishAccountFlow(ctx context.Context, item providerConfig, flow attempt, claims oidcClaims) error {
	if flow.purpose == oidcReauth {
		const clockSkew = 30 * time.Second
		verified := time.Unix(claims.AuthTime, 0)
		if !verified.After(flow.started.Add(-clockSkew)) || verified.After(time.Now().Add(clockSkew)) {
			return ErrCredentials
		}
	}
	if err := o.auth.checkSessionAdmission(ctx, flow.sessionID); err != nil {
		return err
	}
	return o.auth.write(ctx, func(tx *ent.Tx) error {
		value, row, err := directSecuritySession(ctx, tx.Client(), flow.sessionID, false)
		if err != nil {
			return err
		}
		if value.ID != flow.accountID {
			return ErrCredentials
		}
		binding, err := tx.OIDCIdentity.Query().Where(oidcidentity.IssuerEQ(item.issuer),
			oidcidentity.SubjectEQ(claims.Subject)).Only(ctx)
		if flow.purpose == oidcReauth {
			if ent.IsNotFound(err) {
				return ErrCredentials
			}
			if err != nil {
				return err
			}
			if binding.AccountID != value.ID {
				return ErrCredentials
			}
			return markSecurityVerified(ctx, tx, row.ID)
		}
		if err == nil {
			if binding.AccountID == value.ID {
				return nil
			}
			return ErrOIDCInUse
		}
		if !ent.IsNotFound(err) {
			return err
		}
		linked, err := tx.OIDCIdentity.Query().Where(oidcidentity.AccountIDEQ(value.ID),
			oidcidentity.IssuerEQ(item.issuer)).Exist(ctx)
		if err != nil {
			return err
		}
		if linked {
			return ErrOIDCAlreadyLinked
		}
		if err := tx.OIDCIdentity.Create().SetIssuer(item.issuer).SetSubject(claims.Subject).SetAccountID(value.ID).Exec(ctx); err != nil {
			return err
		}
		ctx = audit.WithSessionClient(ctx, audit.ClientForSession(row))
		return audit.Record(ctx, tx, audit.Actor{Identity: value.ID}, "account.oidc.link", value.ID, nil,
			map[string]string{"provider": item.name}, nil)
	})
}

func accountFlowStatus(purpose oidcPurpose, err error) string {
	if purpose == oidcReauth {
		if err != nil {
			return "verify-error"
		}
		return "verified"
	}
	switch {
	case errors.Is(err, ErrOIDCInUse), errors.Is(err, ErrOIDCAlreadyLinked):
		return "link-conflict"
	case err != nil:
		return "link-error"
	default:
		return "linked"
	}
}

func (s Service) RemoveOIDCIdentity(ctx context.Context, authorization, id, rpID string, issuers []string) error {
	if err := s.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		value, _, err := s.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		key, err := strconv.ParseInt(id, 10, 64)
		if err != nil || key <= 0 {
			return ErrOIDCProvider
		}
		removed, err := tx.OIDCIdentity.Delete().Where(oidcidentity.IDEQ(key), oidcidentity.AccountIDEQ(value.ID)).Exec(ctx)
		if err != nil || removed == 0 {
			return err
		}
		remaining, err := s.hasLoginMethod(ctx, tx, value, rpID, issuers)
		if err != nil {
			return err
		}
		if !remaining {
			return ErrLastLoginMethod
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: value.ID}, "account.oidc.unlink", value.ID, nil, nil, nil)
	})
}
