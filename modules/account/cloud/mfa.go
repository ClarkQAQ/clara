package auth

import (
	"context"
	"slices"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountmfa"
	"clara/ent/cloud/desktopdevicegrant"
	"clara/ent/cloud/desktoplogincode"
	"clara/ent/cloud/mfachallenge"
	"clara/ent/cloud/session"
	"clara/internal/apperror"
	"clara/internal/secret"
	"clara/internal/selected/audit/cloud"
	store "clara/internal/store/cloud"
)

const (
	authenticatorSetupTTL = 5 * time.Minute
	mfaLoginTTL           = 5 * time.Minute
	mfaAttemptWindow      = 5 * time.Minute
	mfaAttemptLimit       = 5
)

var (
	ErrMFACode              = apperror.New("mfa_code_invalid", "The verification code is incorrect or has already been used")
	ErrMFAChallenge         = apperror.New("mfa_challenge_invalid", "The authenticator request is invalid or expired")
	ErrMFAAttempts          = apperror.New("mfa_attempts_exceeded", "Too many verification attempts. Try again later")
	ErrAuthenticatorEnabled = apperror.New("authenticator_already_enabled", "An authenticator is already enabled")
	ErrAuthenticatorMissing = apperror.New("authenticator_not_enabled", "An authenticator is not enabled")
	ErrMFAReauthRequired    = apperror.New("mfa_reauth_required", "Verify your authenticator first")
)

type AuthenticatorSetup struct {
	ID              string
	Secret          string
	ProvisioningURI string
	ExpiresAt       int64
}

func authenticatorEnabled(ctx context.Context, db *ent.Client, accountID string) (bool, error) {
	return db.AccountMFA.Query().Where(accountmfa.AccountIDEQ(accountID)).Exist(ctx)
}

func currentAuthenticator(ctx context.Context, db *ent.Client, accountID string) (*ent.AccountMFA, error) {
	value, err := db.AccountMFA.Query().Where(accountmfa.AccountIDEQ(accountID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return value, err
}

func authenticatorScope(accountID, id string) string {
	return "account.mfa:" + accountID + ":" + id
}

func (s Service) BeginAuthenticatorSetup(ctx context.Context, authorization string) (AuthenticatorSetup, error) {
	ctx = store.WithoutDebugLogging(ctx)
	if _, _, err := s.securitySession(ctx, nil, authorization, true); err != nil {
		return AuthenticatorSetup{}, err
	}
	seed, err := authenticatorSeed()
	if err != nil {
		return AuthenticatorSetup{}, err
	}
	id, err := randomToken()
	if err != nil {
		return AuthenticatorSetup{}, err
	}
	box, err := secret.New(s.Config.SecretsConfigKey)
	if err != nil {
		return AuthenticatorSetup{}, err
	}
	var result AuthenticatorSetup
	err = s.write(ctx, func(tx *ent.Tx) error {
		account, login, err := s.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		enabled, err := authenticatorEnabled(ctx, tx.Client(), account.ID)
		if err != nil {
			return err
		}
		if enabled {
			return ErrAuthenticatorEnabled
		}
		idDigest := digest(id)
		ciphertext, err := box.SealText(authenticatorScope(account.ID, idDigest), seed)
		if err != nil {
			return err
		}
		if _, err := tx.MFAChallenge.Delete().Where(mfachallenge.AccountIDEQ(account.ID), mfachallenge.PurposeEQ(mfachallenge.PurposeSetup)).Exec(ctx); err != nil {
			return err
		}
		expires := time.Now().Add(authenticatorSetupTTL).UnixMilli()
		if err := tx.MFAChallenge.Create().SetID(idDigest).SetAccountID(account.ID).SetSessionID(login.ID).
			SetPurpose(mfachallenge.PurposeSetup).SetCiphertext(ciphertext).SetExpiresAt(expires).Exec(ctx); err != nil {
			return err
		}
		label := account.Email
		if label == "" {
			label = account.ID
		}
		result = AuthenticatorSetup{ID: id, Secret: seed, ProvisioningURI: provisioningURI(label, seed), ExpiresAt: expires}
		return nil
	})
	return result, err
}

func (s Service) ConfirmAuthenticatorSetup(ctx context.Context, authorization, id, code string) ([]string, error) {
	ctx = store.WithoutDebugLogging(ctx)
	if len(id) != 64 {
		return nil, ErrMFAChallenge
	}
	if _, _, err := s.securitySession(ctx, nil, authorization, true); err != nil {
		return nil, err
	}
	box, err := secret.New(s.Config.SecretsConfigKey)
	if err != nil {
		return nil, err
	}
	var codes []string
	var denied error
	err = s.write(ctx, func(tx *ent.Tx) error {
		account, login, err := s.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		now := time.Now()
		challenge, err := tx.MFAChallenge.Query().Where(mfachallenge.IDEQ(digest(id)), mfachallenge.PurposeEQ(mfachallenge.PurposeSetup),
			mfachallenge.AccountIDEQ(account.ID), mfachallenge.SessionIDEQ(login.ID), mfachallenge.ExpiresAtGT(now.UnixMilli())).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrMFAChallenge
		}
		if err != nil {
			return err
		}
		if challenge.FailedAttempts >= mfaAttemptLimit {
			return ErrMFAAttempts
		}
		enabled, err := authenticatorEnabled(ctx, tx.Client(), account.ID)
		if err != nil {
			return err
		}
		if enabled {
			return ErrAuthenticatorEnabled
		}
		seed, err := box.OpenText(authenticatorScope(account.ID, challenge.ID), challenge.Ciphertext)
		if err != nil {
			return err
		}
		step, ok := verifyAuthenticatorStep(seed, strings.TrimSpace(code), now, 0)
		if !ok {
			denied = ErrMFACode
			return tx.MFAChallenge.UpdateOneID(challenge.ID).AddFailedAttempts(1).Exec(ctx)
		}
		codesNew, digests, err := newRecoveryCodes()
		if err != nil {
			return err
		}
		if err := tx.AccountMFA.Create().SetID(challenge.ID).SetAccountID(account.ID).SetCiphertext(challenge.Ciphertext).
			SetLastStep(step).SetRecoveryDigests(digests).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Session.UpdateOneID(login.ID).SetAuthenticatorID(challenge.ID).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.DesktopLoginCode.Delete().Where(desktoplogincode.HasSessionWith(session.AccountIDEQ(account.ID))).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.DesktopDeviceGrant.Delete().Where(desktopdevicegrant.HasSessionWith(session.AccountIDEQ(account.ID))).Exec(ctx); err != nil {
			return err
		}
		if err := DeleteMFAChallenges(ctx, tx, account.ID); err != nil {
			return err
		}
		codes = codesNew
		return audit.Record(ctx, tx, audit.Actor{Identity: account.ID}, "account.mfa.enable", account.ID, nil, nil, nil)
	})
	if err != nil {
		return nil, err
	}
	return codes, denied
}

func (s Service) DisableAuthenticator(ctx context.Context, authorization, code string) error {
	return s.changeAuthenticator(ctx, authorization, code, true, func(ctx context.Context, tx *ent.Tx, account *ent.Account, _ *ent.Session, value *ent.AccountMFA) error {
		if err := tx.AccountMFA.DeleteOneID(value.ID).Exec(ctx); err != nil {
			return err
		}
		if err := DeleteMFAChallenges(ctx, tx, account.ID); err != nil {
			return err
		}
		if err := clearTrustedDevices(ctx, tx, account.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: account.ID}, "account.mfa.disable", account.ID, nil, nil, nil)
	})
}

func (s Service) RegenerateAuthenticatorRecoveryCodes(ctx context.Context, authorization, code string) ([]string, error) {
	codes, digests, err := newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	err = s.changeAuthenticator(ctx, authorization, code, true, func(ctx context.Context, tx *ent.Tx, account *ent.Account, _ *ent.Session, value *ent.AccountMFA) error {
		if err := tx.AccountMFA.UpdateOneID(value.ID).SetRecoveryDigests(digests).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: account.ID}, "account.mfa.recovery_regenerate", account.ID, nil, nil, nil)
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

func (s Service) VerifySessionAuthenticator(ctx context.Context, authorization, code string) error {
	return s.changeAuthenticator(ctx, authorization, code, false, func(ctx context.Context, tx *ent.Tx, _ *ent.Account, login *ent.Session, value *ent.AccountMFA) error {
		return tx.Session.UpdateOneID(login.ID).SetAuthenticatorID(value.ID).Exec(ctx)
	})
}

func (s Service) changeAuthenticator(ctx context.Context, authorization, code string, requireRecent bool,
	apply func(context.Context, *ent.Tx, *ent.Account, *ent.Session, *ent.AccountMFA) error) error {
	ctx = store.WithoutDebugLogging(ctx)
	if _, _, err := s.securitySession(ctx, nil, authorization, requireRecent); err != nil {
		return err
	}
	var denied error
	err := s.write(ctx, func(tx *ent.Tx) error {
		account, login, err := s.securitySession(ctx, tx, authorization, requireRecent)
		if err != nil {
			return err
		}
		value, err := currentAuthenticator(ctx, tx.Client(), account.ID)
		if err != nil {
			return err
		}
		if value == nil {
			return ErrAuthenticatorMissing
		}
		denied, err = s.consumeAuthenticatorCode(ctx, tx, value, code, true)
		if err != nil || denied != nil {
			return err
		}
		return apply(ctx, tx, account, login, value)
	})
	if err != nil {
		return err
	}
	return denied
}

// VerifyAuthenticatorCode consumes an app code for the account. Commit a denial so throttling persists.
func (s Service) VerifyAuthenticatorCode(ctx context.Context, tx *ent.Tx, accountID, code string) (denied, err error) {
	ctx = store.WithoutDebugLogging(ctx)
	value, err := currentAuthenticator(ctx, tx.Client(), accountID)
	if err != nil || value == nil {
		return ErrAuthenticatorMissing, err
	}
	return s.consumeAuthenticatorCode(ctx, tx, value, code, false)
}

func (s Service) consumeAuthenticatorCode(ctx context.Context, tx *ent.Tx, value *ent.AccountMFA, code string, recovery bool) (denied, err error) {
	now := time.Now()
	attempts, retryAt := value.FailedAttempts, value.RetryAt
	if retryAt <= now.UnixMilli() {
		attempts, retryAt = 0, now.Add(mfaAttemptWindow).UnixMilli()
	}
	if attempts >= mfaAttemptLimit {
		return ErrMFAAttempts, nil
	}
	update := tx.AccountMFA.UpdateOneID(value.ID)
	if index := recoveryCodeIndex(value.RecoveryDigests, code); recovery && index >= 0 {
		remaining := slices.Delete(slices.Clone(value.RecoveryDigests), index, index+1)
		return nil, update.SetRecoveryDigests(remaining).SetFailedAttempts(0).SetRetryAt(0).Exec(ctx)
	}
	box, err := secret.New(s.Config.SecretsConfigKey)
	if err != nil {
		return nil, err
	}
	seed, err := box.OpenText(authenticatorScope(value.AccountID, value.ID), value.Ciphertext)
	if err != nil {
		return nil, err
	}
	if step, ok := verifyAuthenticatorStep(seed, strings.TrimSpace(code), now, value.LastStep); ok {
		return nil, update.SetLastStep(step).SetFailedAttempts(0).SetRetryAt(0).Exec(ctx)
	}
	return ErrMFACode, update.SetFailedAttempts(attempts + 1).SetRetryAt(retryAt).Exec(ctx)
}

func DeleteMFAChallenges(ctx context.Context, tx *ent.Tx, accountID string) error {
	_, err := tx.MFAChallenge.Delete().Where(mfachallenge.AccountIDEQ(accountID)).Exec(ctx)
	return err
}
