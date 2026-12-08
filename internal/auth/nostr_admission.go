package auth

import (
	"context"
	"time"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/runtimesettings"
)

var ErrNostrDisabled = apperror.New("nostr_disabled", "Nostr sign-in is disabled")

func (s Service) NostrEnabled() bool { return s.Config.Nostr }

func (s Service) CheckNostrAdmission(ctx context.Context, pubkey string) error {
	if !s.NostrEnabled() {
		return ErrNostrDisabled
	}
	if s.Settings == nil {
		return nil
	}
	settings, revision := s.Settings.AccountRevision()
	if settings.NostrAdmission == runtimesettings.NostrAdmissionOff {
		return nil
	}
	return s.AuthZEN.Check(ctx, pubkey, settings.NostrAdmission, revision)
}

func (s Service) checkAdmissionSource(ctx context.Context, pubkey, accountID, originID string) error {
	if pubkey == "" {
		return nil
	}
	if originID != "" {
		accountID = originID
	}
	profile, err := s.accountProfile(ctx, accountID)
	if err != nil {
		return err
	}
	if profile.NostrPubkey != pubkey {
		return ErrCredentials
	}
	return s.CheckNostrAdmission(ctx, pubkey)
}

func (s Service) checkSessionAdmission(ctx context.Context, digest string) error {
	if digest == "" {
		return ErrCredentials
	}
	login, err := s.DB.SessionIdentity(ctx, digest)
	if ent.IsNotFound(err) {
		return ErrCredentials
	}
	if err != nil {
		return err
	}
	if login.ExpiresAt <= time.Now().UnixMilli() {
		return ErrCredentials
	}
	return s.checkAdmissionSource(ctx, login.NostrPubkey, login.AccountID, login.OriginID)
}
