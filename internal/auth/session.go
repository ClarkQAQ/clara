package auth

import (
	"context"
	"strings"
	"time"
	"uuid"

	"clara/internal/audit"
	"clara/internal/db/ent"
	"clara/internal/db/ent/session"
)

// SessionClient identifies a browser profile or a Desktop installation.
type SessionClient struct {
	ID              string
	Browser         string
	Platform        string
	DeviceName      string
	authenticatorID string
}

func BrowserSessionClient(browserID, userAgent string) SessionClient {
	var client SessionClient
	if parsed, err := uuid.Parse(browserID); err == nil && strings.EqualFold(browserID, parsed.String()) {
		client.ID = parsed.String()
	}
	agent := strings.ToLower(userAgent)
	switch {
	case strings.Contains(agent, "edg/"), strings.Contains(agent, "edga/"), strings.Contains(agent, "edgios/"):
		client.Browser = "Edge"
	case strings.Contains(agent, "opr/"), strings.Contains(agent, "opios/"):
		client.Browser = "Opera"
	case strings.Contains(agent, "samsungbrowser/"):
		client.Browser = "Samsung Internet"
	case strings.Contains(agent, "firefox/"), strings.Contains(agent, "fxios/"):
		client.Browser = "Firefox"
	case strings.Contains(agent, "chrome/"), strings.Contains(agent, "crios/"):
		client.Browser = "Chrome"
	case strings.Contains(agent, "safari/"):
		client.Browser = "Safari"
	}
	switch {
	case strings.Contains(agent, "iphone"):
		client.Platform, client.DeviceName = "ios", "iPhone"
	case strings.Contains(agent, "ipad"):
		client.Platform, client.DeviceName = "ipados", "iPad"
	case strings.Contains(agent, "android"):
		client.Platform = "android"
	case strings.Contains(agent, "windows"):
		client.Platform = "windows"
	case strings.Contains(agent, "macintosh"), strings.Contains(agent, "mac os x"):
		client.Platform = "macos"
	case strings.Contains(agent, "cros"):
		client.Platform = "chromeos"
	case strings.Contains(agent, "linux"):
		client.Platform = "linux"
	}
	return client
}

func firstSessionClient(clients []SessionClient) SessionClient {
	if len(clients) == 0 {
		return SessionClient{}
	}
	return clients[0]
}

func AuditSession(ctx context.Context, authorization string) context.Context {
	return audit.WithSession(ctx, sessionDigest(authorization))
}

func (s Service) issueSession(ctx context.Context, tx *ent.Tx, accountID, token string, client SessionClient, desktop bool, nostrPubkey string) error {
	if client.ID != "" {
		previous, err := tx.Session.Query().Where(session.AccountIDEQ(accountID), session.DesktopEQ(desktop),
			session.ClientIDEQ(client.ID), session.OriginIDEQ("")).OnlyID(ctx)
		switch {
		case ent.IsNotFound(err):
		case err != nil:
			return err
		default:
			if err := tx.Session.DeleteOneID(previous).Exec(ctx); err != nil {
				return err
			}
		}
	}
	now := time.Now()
	row, err := tx.Session.Create().SetID(digest(token)).SetAccountID(accountID).
		SetExpiresAt(now.Add(s.accountSettings().SessionTTL).UnixMilli()).SetSignedInAt(now.UnixMilli()).
		SetClientID(client.ID).SetDesktop(desktop).SetNostrPubkey(nostrPubkey).
		SetAuthenticatorID(client.authenticatorID).
		SetBrowser(client.Browser).SetPlatform(client.Platform).SetDeviceName(client.DeviceName).Save(ctx)
	if err != nil {
		return err
	}
	ctx = audit.WithSessionClient(ctx, audit.ClientForSession(row))
	return audit.Record(ctx, tx, audit.Actor{Identity: accountID}, "account.login", accountID, nil, nil, nil)
}
