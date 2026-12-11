package auth

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/mfachallenge"
	"clara/internal/db/ent/oidcidentity"
	"clara/internal/db/ent/passkey"
	"clara/internal/db/entstore"
)

const mfaLoginPrefix = "mfa_"

type SignInResult struct {
	Token     string
	Challenge string
}

type signInFactor string

const (
	passwordFactor signInFactor = "password"
	passkeyFactor  signInFactor = "passkey"
	oidcFactor     signInFactor = "oidc"
	nostrFactor    signInFactor = "nostr"
)

type mfaLoginData struct {
	Factor signInFactor
	Proof  string
	Client SessionClient
}

func passwordProof(value *ent.Account) string {
	return digest(value.Email + "\x00" + value.PasswordHash)
}

func (s Service) signIn(ctx context.Context, tx *ent.Tx, accountID string, client SessionClient, factor signInFactor, proof string) (SignInResult, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	authenticator, err := currentAuthenticator(ctx, tx.Client(), accountID)
	if err != nil {
		return SignInResult{}, err
	}
	token, err := randomToken()
	if err != nil {
		return SignInResult{}, err
	}
	if authenticator == nil {
		err = s.issueSession(ctx, tx, accountID, token, client, false, factorNostrPubkey(factor, proof))
		return SignInResult{Token: token}, err
	}
	data, err := json.Marshal(mfaLoginData{Factor: factor, Proof: proof, Client: client})
	if err != nil {
		return SignInResult{}, err
	}
	challenge := mfaLoginPrefix + token
	err = tx.MFAChallenge.Create().SetID(digest(challenge)).SetAccountID(accountID).
		SetPurpose(mfachallenge.PurposeLogin).SetAuthenticatorID(authenticator.ID).SetLoginData(data).
		SetExpiresAt(time.Now().Add(mfaLoginTTL).UnixMilli()).Exec(ctx)
	return SignInResult{Challenge: challenge}, err
}

func readMFALoginChallenge(ctx context.Context, db *ent.Client, challenge string) (*ent.MFAChallenge, mfaLoginData, error) {
	var data mfaLoginData
	if len(challenge) != len(mfaLoginPrefix)+64 || !strings.HasPrefix(challenge, mfaLoginPrefix) {
		return nil, data, ErrMFAChallenge
	}
	value, err := db.MFAChallenge.Query().Where(mfachallenge.IDEQ(digest(challenge)),
		mfachallenge.PurposeEQ(mfachallenge.PurposeLogin), mfachallenge.ExpiresAtGT(time.Now().UnixMilli())).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, data, ErrMFAChallenge
	}
	if err != nil {
		return nil, data, err
	}
	err = json.Unmarshal(value.LoginData, &data)
	return value, data, err
}

func (s Service) CompleteMFALogin(ctx context.Context, challenge, code string) (*ent.Account, string, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	_, data, err := readMFALoginChallenge(ctx, s.DB.Client, challenge)
	if err != nil {
		return nil, "", err
	}
	if data.Factor == nostrFactor {
		if err := s.CheckNostrAdmission(ctx, data.Proof); err != nil {
			return nil, "", err
		}
	}
	token, err := randomToken()
	if err != nil {
		return nil, "", err
	}
	var account *ent.Account
	var denied error
	err = s.write(ctx, func(tx *ent.Tx) error {
		pending, data, err := readMFALoginChallenge(ctx, tx.Client(), challenge)
		if err != nil {
			return err
		}
		account, err = s.DB.LockAccount(ctx, tx, pending.AccountID)
		if ent.IsNotFound(err) || (err == nil && account.Disabled) {
			return ErrMFAChallenge
		}
		if err != nil {
			return err
		}
		authenticator, err := currentAuthenticator(ctx, tx.Client(), account.ID)
		if err != nil {
			return err
		}
		if authenticator == nil || authenticator.ID != pending.AuthenticatorID {
			return ErrMFAChallenge
		}
		valid, err := loginFactorValid(ctx, tx, account, data)
		if err != nil {
			return err
		}
		if !valid {
			return ErrMFAChallenge
		}
		denied, err = s.consumeAuthenticatorCode(ctx, tx, authenticator, code, true)
		if denied != nil || err != nil {
			return err
		}
		if err := tx.MFAChallenge.DeleteOneID(pending.ID).Exec(ctx); err != nil {
			return err
		}
		data.Client.authenticatorID = authenticator.ID
		return s.issueSession(ctx, tx, account.ID, token, data.Client, false, factorNostrPubkey(data.Factor, data.Proof))
	})
	if err != nil {
		return nil, "", err
	}
	if denied != nil {
		return nil, "", denied
	}
	return account.Unwrap(), token, nil
}

func loginFactorValid(ctx context.Context, tx *ent.Tx, value *ent.Account, data mfaLoginData) (bool, error) {
	switch data.Factor {
	case passwordFactor:
		return value.PasswordHash != "" && passwordProof(value) == data.Proof, nil
	case passkeyFactor:
		return tx.Passkey.Query().Where(passkey.IDEQ(data.Proof), passkey.AccountIDEQ(value.ID)).Exist(ctx)
	case oidcFactor:
		id, err := strconv.ParseInt(data.Proof, 10, 64)
		if err != nil || id <= 0 {
			return false, nil
		}
		return tx.OIDCIdentity.Query().Where(oidcidentity.IDEQ(id), oidcidentity.AccountIDEQ(value.ID)).Exist(ctx)
	case nostrFactor:
		return value.NostrPubkey != "" && value.NostrPubkey == data.Proof, nil
	default:
		return false, nil
	}
}

func factorNostrPubkey(factor signInFactor, proof string) string {
	if factor == nostrFactor {
		return proof
	}
	return ""
}
