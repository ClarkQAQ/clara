package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
)

var ErrProtected = errors.New("无法更改当前账号或最后一个启用的管理员")
var ErrInactive = errors.New("目标账号已停用")
var ErrDisplayName = errors.New("显示名最多 80 个字符，且不能包含控制字符")
var ErrBusy = errors.New("账号还有排队或进行中的会话")

func snapshot(value query.Account) map[string]any {
	return map[string]any{"email": value.Email, "display_name": value.DisplayName, "admin": value.Admin != 0, "enabled": value.Disabled == 0, "created_at": value.CreatedAt}
}

func (s Service) Actor(ctx context.Context, authorization string, identity string) (audit.Actor, error) {
	var origin string
	err := s.DB.QueryRowContext(ctx, "SELECT origin_id FROM sessions WHERE digest=? AND account_id=? AND expires_at>?",
		digest(strings.TrimPrefix(authorization, "Bearer ")), identity, time.Now().UnixMilli()).Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrCredentials
	}
	return audit.Actor{Origin: origin, Identity: identity}, err
}

type Edit struct {
	ID, Email, Password string
	DisplayName         *string
	Admin, Enabled      bool
}

func (s Service) Edit(ctx context.Context, actor audit.Actor, input Edit) (query.Account, error) {
	email, err := normalizeEmail(input.Email)
	if err != nil {
		return query.Account{}, err
	}
	var displayName any
	if input.DisplayName != nil {
		name := strings.TrimSpace(*input.DisplayName)
		if utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return query.Account{}, ErrDisplayName
		}
		displayName = name
	}
	var hash string
	if input.Password != "" {
		hash, err = passwordHash(ctx, input.Password)
		if err != nil {
			return query.Account{}, err
		}
	}
	var value query.Account
	err = s.DB.Atomic(ctx, []db.Module{db.Audit}, func(tx *sql.Tx) error {
		value, err = query.New(tx).AccountByID(ctx, input.ID)
		if err != nil {
			return err
		}
		if err := protect(ctx, tx, actor, value, input.Admin, input.Enabled); err != nil {
			return err
		}
		before := snapshot(value)
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE email=? AND id<>?)", email, input.ID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrEmailInUse
		}
		_, err = tx.ExecContext(ctx, `UPDATE accounts SET email=?,display_name=coalesce(?,display_name),admin=?,disabled=?,password_hash=coalesce(nullif(?,''),password_hash) WHERE id=?`,
			email, displayName, input.Admin, !input.Enabled, hash, input.ID)
		if err != nil {
			return err
		}
		if !input.Enabled || hash != "" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE account_id=?", input.ID); err != nil {
				return err
			}
		}
		value, err = query.New(tx).AccountByID(ctx, input.ID)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.update", input.ID, before, snapshot(value), map[string]bool{"password_reset": hash != ""})
	})
	return value, err
}

func protect(ctx context.Context, tx *sql.Tx, actor audit.Actor, value query.Account, admin, enabled bool) error {
	if value.ID == actor.Identity && (!admin || !enabled) {
		return ErrProtected
	}
	if value.Admin == 0 || value.Disabled != 0 || (admin && enabled) {
		return nil
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM accounts WHERE admin=1 AND disabled=0").Scan(&count); err != nil {
		return err
	}
	if count <= 1 {
		return ErrProtected
	}
	return nil
}

func (s Service) Delete(ctx context.Context, actor audit.Actor, id string) error {
	return s.DB.Atomic(ctx, append(db.OwnerModules(), db.Audit), func(tx *sql.Tx) error {
		value, err := query.New(tx).AccountByID(ctx, id)
		if err != nil {
			return err
		}
		if err := protect(ctx, tx, actor, value, false, false); err != nil {
			return err
		}
		var busy bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations.turns t JOIN conversations.conversations c ON c.id=t.conversation_id
		 WHERE c.account_id=? AND t.state IN ('queued','running'))`, id).Scan(&busy)
		if err != nil {
			return err
		}
		if busy {
			return ErrBusy
		}
		for _, module := range db.OwnerModules() {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+string(module)+".account_owners WHERE id=?", id); err != nil {
				return err
			}
		}
		if err := audit.Record(ctx, tx, actor, "account.delete", id, snapshot(value), nil, nil); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM accounts WHERE id=?", id)
		return err
	})
}

func (s Service) Grant(ctx context.Context, authorization, target string) (string, int64, error) {
	token, err := randomToken()
	if err != nil {
		return "", 0, err
	}
	var expires int64
	err = s.DB.Atomic(ctx, []db.Module{db.Audit}, func(tx *sql.Tx) error {
		source := digest(strings.TrimPrefix(authorization, "Bearer "))
		now := time.Now()
		actor, end, err := adminSession(ctx, tx, source, now.UnixMilli())
		if err != nil {
			return err
		}
		value, err := query.New(tx).AccountByID(ctx, target)
		if err != nil {
			return err
		}
		if value.Disabled != 0 {
			return ErrInactive
		}
		expires = min(now.Add(5*time.Minute).UnixMilli(), end)
		if _, err := tx.ExecContext(ctx, "INSERT INTO login_grants VALUES(?,?,?,?)", digest(token), source, target, expires); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.login_link.create", target, nil, nil, map[string]int64{"expires_at": expires})
	})
	if err != nil {
		return "", 0, err
	}
	return token, expires, nil
}

func (s Service) Redeem(ctx context.Context, grant string) (query.Account, string, error) {
	if len(grant) != 64 {
		return query.Account{}, "", ErrCredentials
	}
	token, err := randomToken()
	if err != nil {
		return query.Account{}, "", err
	}
	var value query.Account
	err = s.DB.Atomic(ctx, []db.Module{db.Audit}, func(tx *sql.Tx) error {
		now := time.Now()
		var source, target string
		err := tx.QueryRowContext(ctx, "DELETE FROM login_grants WHERE digest=? AND expires_at>? RETURNING source_session,target_id", digest(grant), now.UnixMilli()).Scan(&source, &target)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		actor, end, err := adminSession(ctx, tx, source, now.UnixMilli())
		if err != nil {
			return err
		}
		value, err = query.New(tx).AccountByID(ctx, target)
		if err != nil {
			return err
		}
		if value.Disabled != 0 {
			return ErrCredentials
		}
		origin := actor.Origin
		if origin == "" {
			origin = actor.Identity
		}
		expires := min(end, now.Add(15*time.Minute).UnixMilli())
		if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(digest,account_id,expires_at,origin_id) VALUES(?,?,?,?)", digest(token), target, expires, origin); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.login_link.redeem", target, nil, nil, map[string]int64{"session_expires_at": expires})
	})
	if err != nil {
		return query.Account{}, "", err
	}
	return value, token, nil
}

func adminSession(ctx context.Context, tx *sql.Tx, digest string, now int64) (audit.Actor, int64, error) {
	var actor audit.Actor
	var expires int64
	err := tx.QueryRowContext(ctx, `SELECT s.origin_id,s.account_id,s.expires_at FROM sessions s JOIN accounts a ON a.id=s.account_id
	 WHERE s.digest=? AND s.expires_at>? AND a.admin=1 AND a.disabled=0`, digest, now).Scan(&actor.Origin, &actor.Identity, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrCredentials
	}
	return actor, expires, err
}
