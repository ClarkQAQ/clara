package audit

import (
	"context"
	"slices"

	"clara/internal/db/ent"
	"clara/internal/db/ent/auditentry"
	"clara/internal/db/ent/session"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	BrowserClient   = "browser"
	DesktopClient   = "desktop"
	DelegatedClient = "delegated"
)

type SessionClient struct {
	Type       string
	Browser    string
	Platform   string
	DeviceName string
}

func ClientForSession(row *ent.Session) SessionClient {
	var kind string
	switch {
	case row.OriginID != "":
		kind = DelegatedClient
	case row.Desktop:
		kind = DesktopClient
	case row.ClientID != "" || row.Browser != "" || row.Platform != "":
		kind = BrowserClient
	}
	return SessionClient{Type: kind, Browser: row.Browser, Platform: row.Platform, DeviceName: row.DeviceName}
}

var securityActions = []string{
	"account.login", "account.login_link.redeem", "account.logout",
	"account.session.revoke", "account.session.revoke_all", "account.device.trust", "account.device.untrust",
	"account.password.change", "account.email.change", "account.update",
	"account.passkey.add", "account.passkey.rename", "account.passkey.remove", "account.passkey.counter_anomaly",
	"account.mfa.enable", "account.mfa.disable", "account.mfa.recovery_regenerate",
	"account.nostr.link", "account.nostr.unlink", "account.oidc.link", "account.oidc.unlink", "account.api_key.rotate",
}

type securitySessionKey struct{}
type securityClientKey struct{}

func WithSession(ctx context.Context, digest string) context.Context {
	if digest == "" {
		return ctx
	}
	return context.WithValue(ctx, securitySessionKey{}, digest)
}

func WithSessionClient(ctx context.Context, client SessionClient) context.Context {
	return context.WithValue(ctx, securityClientKey{}, client)
}

func securityClient(ctx context.Context, tx *ent.Tx, actor Actor, action, target string) (SessionClient, error) {
	if !slices.Contains(securityActions, action) {
		return SessionClient{}, nil
	}
	if client, ok := ctx.Value(securityClientKey{}).(SessionClient); ok {
		return client, nil
	}
	key, _ := ctx.Value(securitySessionKey{}).(string)
	if key == "" || actor.Origin != actor.Identity || actor.Identity != target {
		return SessionClient{}, nil
	}
	row, err := tx.Session.Query().Where(session.IDEQ(key), session.AccountIDEQ(target), session.OriginIDEQ("")).Only(ctx)
	if ent.IsNotFound(err) {
		return SessionClient{}, nil
	}
	if err != nil {
		return SessionClient{}, err
	}
	return ClientForSession(row), nil
}

type SecurityCursor struct {
	At int64
	ID int64
}

func SecurityHistory(ctx context.Context, db *ent.Client, accountID string, cursor SecurityCursor, limit int) ([]*ent.AuditEntry, error) {
	query := db.AuditEntry.Query().Where(auditentry.TargetIDEQ(accountID), auditentry.ActionIn(securityActions...)).
		Select(auditentry.FieldID, auditentry.FieldAction, auditentry.FieldCreatedAt,
			auditentry.FieldClientType, auditentry.FieldBrowser, auditentry.FieldPlatform, auditentry.FieldDeviceName).
		Order(auditentry.ByCreatedAt(entsql.OrderDesc()), auditentry.ByID(entsql.OrderDesc())).Limit(limit)
	if cursor.ID > 0 {
		query.Where(auditentry.Or(auditentry.CreatedAtLT(cursor.At),
			auditentry.And(auditentry.CreatedAtEQ(cursor.At), auditentry.IDLT(cursor.ID))))
	}
	return query.All(ctx)
}
