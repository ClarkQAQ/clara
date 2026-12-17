package auth

import (
	"context"
	"time"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/db/ent"
	"clara/internal/db/ent/emailchange"
	"clara/internal/db/ent/logingrant"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/session"
	"clara/internal/db/ent/trusteddevice"
	"clara/internal/id"
	entsql "entgo.io/ent/dialect/sql"
)

var ErrDeviceTrustUnavailable = apperror.New("trusted_device_unavailable", "This session cannot be marked as a trusted device")

type SessionInfo struct {
	ID              string
	Current         bool
	Browser         string
	Platform        string
	DeviceName      string
	SignedInAt      int64
	Desktop         bool
	Delegated       bool
	BrowserClient   bool
	TrustedDeviceID string
	CanTrust        bool
}

type deviceClient struct {
	id      string
	desktop bool
}

func (s Service) Sessions(ctx context.Context, accountID, authorization string) ([]SessionInfo, error) {
	items, _, err := s.SessionOverview(ctx, accountID, authorization)
	return items, err
}

func (s Service) SessionOverview(ctx context.Context, accountID, authorization string) ([]SessionInfo, []*ent.TrustedDevice, error) {
	var items []SessionInfo
	var devices []*ent.TrustedDevice
	current := sessionDigest(authorization)
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Session.Query().Where(session.AccountIDEQ(accountID)).
			Order(session.BySignedInAt(entsql.OrderDesc()), session.ByID()).All(ctx)
		if err != nil {
			return err
		}
		devices, err = tx.TrustedDevice.Query().Where(trusteddevice.AccountIDEQ(accountID)).
			Order(trusteddevice.ByTrustedAt(entsql.OrderDesc()), trusteddevice.ByID()).All(ctx)
		if err != nil {
			return err
		}
		enabled, err := authenticatorEnabled(ctx, tx.Client(), accountID)
		if err != nil {
			return err
		}
		trusted := make(map[deviceClient]string, len(devices))
		for _, device := range devices {
			trusted[deviceClient{device.ClientID, device.Desktop}] = device.ID
		}
		for _, row := range rows {
			client := audit.ClientForSession(row)
			trustedID := ""
			if row.OriginID == "" {
				trustedID = trusted[deviceClient{row.ClientID, row.Desktop}]
			}
			items = append(items, SessionInfo{
				ID: row.ID, Current: row.ID == current,
				Browser: client.Browser, Platform: client.Platform, DeviceName: client.DeviceName, SignedInAt: row.SignedInAt,
				Desktop: row.Desktop, Delegated: row.OriginID != "", BrowserClient: client.Type == audit.BrowserClient,
				TrustedDeviceID: trustedID, CanTrust: enabled && row.ID == current && row.OriginID == "" && row.ClientID != "" && trustedID == "",
			})
		}
		return nil
	})
	return items, devices, err
}

func (s Service) TrustCurrentDevice(ctx context.Context, authorization, code string) error {
	if err := s.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	var denied error
	err := s.write(ctx, func(tx *ent.Tx) error {
		owner, login, err := s.securitySession(ctx, tx, authorization, false)
		if err != nil {
			return err
		}
		if login.ClientID == "" {
			return ErrDeviceTrustUnavailable
		}
		exists, err := tx.TrustedDevice.Query().Where(trustedDeviceForSession(login)...).Exist(ctx)
		if err != nil || exists {
			return err
		}
		denied, err = s.VerifyAuthenticatorCode(ctx, tx, owner.ID, code)
		if err != nil || denied != nil {
			return err
		}
		if err := tx.TrustedDevice.Create().SetID(id.New("trusted")).SetAccountID(owner.ID).SetClientID(login.ClientID).
			SetDesktop(login.Desktop).SetBrowser(login.Browser).SetPlatform(login.Platform).SetDeviceName(login.DeviceName).
			SetTrustedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			return err
		}
		ctx = audit.WithSessionClient(ctx, audit.ClientForSession(login))
		return audit.Record(ctx, tx, audit.Actor{Identity: owner.ID}, "account.device.trust", owner.ID, nil, nil, nil)
	})
	if err != nil {
		return err
	}
	return denied
}

func (s Service) RemoveTrustedDevice(ctx context.Context, authorization, key string) error {
	if err := s.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		owner, login, err := s.securitySession(ctx, tx, authorization, false)
		if err != nil {
			return err
		}
		count, err := tx.TrustedDevice.Delete().Where(trusteddevice.AccountIDEQ(owner.ID), trusteddevice.IDEQ(key)).Exec(ctx)
		if err != nil || count == 0 {
			return err
		}
		ctx = audit.WithSessionClient(ctx, audit.ClientForSession(login))
		return audit.Record(ctx, tx, audit.Actor{Identity: owner.ID}, "account.device.untrust", owner.ID, nil, nil, nil)
	})
}

func trustedDeviceForSession(row *ent.Session) []predicate.TrustedDevice {
	return []predicate.TrustedDevice{trusteddevice.AccountIDEQ(row.AccountID), trusteddevice.ClientIDEQ(row.ClientID), trusteddevice.DesktopEQ(row.Desktop)}
}

func clearTrustedDevices(ctx context.Context, tx *ent.Tx, accountID string) error {
	_, err := tx.TrustedDevice.Delete().Where(trusteddevice.AccountIDEQ(accountID)).Exec(ctx)
	return err
}

func (s Service) RevokeSession(ctx context.Context, actor audit.Actor, key string) error {
	return s.write(ctx, func(tx *ent.Tx) error {
		return revokeSession(ctx, tx, actor, key)
	})
}

// RevokeDesktopSession targets the exact desktop sign-in shown to the administrator.
func (s Service) RevokeDesktopSession(ctx context.Context, actor audit.Actor, accountID, key string) error {
	return s.write(ctx, func(tx *ent.Tx) error {
		row, err := tx.Session.Query().Where(session.IDEQ(key), session.AccountIDEQ(accountID), session.DesktopEQ(true)).Only(ctx)
		if err != nil {
			return err
		}
		return revokeSessionRow(ctx, tx, actor, row)
	})
}

func (s Service) RevokeSignInSession(ctx context.Context, authorization, key string) error {
	if err := s.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		owner, login, err := findSecuritySession(ctx, tx.Client(), sessionDigest(authorization))
		if err != nil {
			return err
		}
		return revokeSession(ctx, tx, audit.Actor{Identity: owner.ID, Origin: login.OriginID}, key)
	})
}

func revokeSession(ctx context.Context, tx *ent.Tx, actor audit.Actor, key string) error {
	row, err := tx.Session.Query().Where(session.IDEQ(key), session.AccountIDEQ(actor.Identity)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return revokeSessionRow(ctx, tx, actor, row)
}

func revokeSessionRow(ctx context.Context, tx *ent.Tx, actor audit.Actor, row *ent.Session) error {
	if err := tx.Session.DeleteOneID(row.ID).Exec(ctx); err != nil {
		return err
	}
	if row.OriginID == "" && row.ClientID != "" {
		if _, err := tx.TrustedDevice.Delete().Where(trustedDeviceForSession(row)...).Exec(ctx); err != nil {
			return err
		}
	}
	ctx = audit.WithSessionClient(ctx, audit.ClientForSession(row))
	var details any
	if row.Desktop {
		details = map[string]string{"device_id": row.ClientID}
	}
	return audit.Record(ctx, tx, actor, "account.session.revoke", row.AccountID,
		map[string]bool{"active": true}, map[string]bool{"active": false}, details)
}

func (s Service) RevokeAllSessions(ctx context.Context, authorization string) error {
	if err := s.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	return s.write(ctx, func(tx *ent.Tx) error {
		owner, login, err := s.securitySession(ctx, tx, authorization, false)
		if err != nil {
			return err
		}
		if err := revokeAccountSessions(ctx, tx, owner.ID); err != nil {
			return err
		}
		if err := clearTrustedDevices(ctx, tx, owner.ID); err != nil {
			return err
		}
		ctx = audit.WithSessionClient(ctx, audit.ClientForSession(login))
		return audit.Record(ctx, tx, audit.Actor{Identity: owner.ID}, "account.session.revoke_all", owner.ID, nil, nil, nil)
	})
}

func revokeAccountSessions(ctx context.Context, tx *ent.Tx, accountID string) error {
	// Revoking a source session also removes its sign-in grants and Desktop codes.
	if _, err := tx.Session.Delete().Where(session.Or(session.AccountIDEQ(accountID), session.OriginIDEQ(accountID))).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.LoginGrant.Delete().Where(logingrant.TargetIDEQ(accountID)).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.EmailChange.Delete().Where(emailchange.AccountIDEQ(accountID)).Exec(ctx); err != nil {
		return err
	}
	return DeleteMFAChallenges(ctx, tx, accountID)
}
