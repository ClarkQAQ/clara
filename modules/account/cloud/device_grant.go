package auth

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/desktopdevicegrant"
	"clara/internal/apperror"
)

var (
	ErrDevicePending = apperror.New("authorization_pending", "Waiting for device authorization")
	ErrDeviceDenied  = apperror.New("access_denied", "Device authorization was denied")
	ErrDeviceExpired = apperror.New("expired_token", "The device code has expired or is invalid")
)

type DeviceGrant struct {
	DeviceCode string
	UserCode   string
	Lifetime   time.Duration
}

func (s Service) StartDeviceGrant(ctx context.Context) (DeviceGrant, error) {
	for {
		secret, err := randomToken()
		if err != nil {
			return DeviceGrant{}, err
		}
		short := strings.ToUpper(rand.Text()[:8])
		err = s.DB.Write(ctx, func(tx *ent.Tx) error {
			return tx.DesktopDeviceGrant.Create().SetID(digest(secret)).
				SetUserCode(digest(short)).SetExpiresAt(time.Now().Add(desktopCodeTTL).UnixMilli()).Exec(ctx)
		})
		if ent.IsConstraintError(err) {
			continue
		}
		if err != nil {
			return DeviceGrant{}, err
		}
		return DeviceGrant{DeviceCode: secret, UserCode: short[:4] + "-" + short[4:], Lifetime: desktopCodeTTL}, nil
	}
}

func (s Service) DecideDeviceGrant(ctx context.Context, authorization, userCode string, approve bool) error {
	source := sessionDigest(authorization)
	if err := s.checkSessionAdmission(ctx, source); err != nil {
		return err
	}
	code := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(userCode), "-", ""))
	return s.write(ctx, func(tx *ent.Tx) error {
		if _, err := desktopBrowserSession(ctx, tx, source); err != nil {
			return err
		}
		n, err := tx.DesktopDeviceGrant.Update().Where(
			desktopdevicegrant.UserCodeEQ(digest(code)), desktopdevicegrant.SourceSessionIsNil(),
			desktopdevicegrant.ExpiresAtGT(time.Now().UnixMilli()),
		).SetSourceSession(source).SetDenied(!approve).Save(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrDeviceExpired
		}
		return nil
	})
}

func (s Service) ExchangeDeviceGrant(ctx context.Context, code string, client SessionClient) (string, error) {
	if !validDesktopKey(client.ID) {
		return "", ErrDesktopLoginRequest
	}
	id := digest(code)
	grant, err := s.DB.DesktopDeviceGrant.Get(ctx, id)
	if ent.IsNotFound(err) {
		return "", ErrDeviceExpired
	}
	if err != nil {
		return "", err
	}
	switch {
	case grant.ExpiresAt <= time.Now().UnixMilli():
		return "", ErrDeviceExpired
	case grant.Denied:
		return "", ErrDeviceDenied
	case grant.SourceSession == "":
		return "", ErrDevicePending
	}
	if err := s.checkSessionAdmission(ctx, grant.SourceSession); err != nil {
		return "", err
	}
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	err = s.write(ctx, func(tx *ent.Tx) error {
		n, err := tx.DesktopDeviceGrant.Delete().Where(
			desktopdevicegrant.IDEQ(id), desktopdevicegrant.SourceSessionEQ(grant.SourceSession),
			desktopdevicegrant.ExpiresAtGT(time.Now().UnixMilli()),
		).Exec(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrDeviceExpired
		}
		browser, err := desktopBrowserSession(ctx, tx, grant.SourceSession)
		if err != nil {
			return err
		}
		return issueDesktopSession(ctx, tx, browser, token, client)
	})
	if err != nil {
		return "", err
	}
	return token, nil
}
