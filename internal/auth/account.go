package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
)

type KeyInfo struct {
	LastFour  string
	CreatedAt int64
}

type SessionInfo struct {
	ID      string
	Expires int64
}

func (s Service) APIKey(ctx context.Context, account string) (KeyInfo, error) {
	var value KeyInfo
	err := s.DB.QueryRowContext(ctx, "SELECT last_four,created_at FROM api_keys WHERE account_id=?", account).Scan(&value.LastFour, &value.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return value, err
}

func (s Service) RotateKey(ctx context.Context, actor audit.Actor) (string, KeyInfo, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", KeyInfo{}, err
	}
	token := "clara_" + hex.EncodeToString(raw[:])
	info := KeyInfo{LastFour: token[len(token)-4:], CreatedAt: time.Now().UnixMilli()}
	err := s.DB.Atomic(ctx, []db.Module{db.Audit}, func(tx *sql.Tx) error {
		var previous sql.NullInt64
		if err := tx.QueryRowContext(ctx, "SELECT (SELECT created_at FROM api_keys WHERE account_id=?)", actor.Identity).Scan(&previous); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO api_keys VALUES(?,?,?,?) ON CONFLICT(account_id)
		DO UPDATE SET digest=excluded.digest,last_four=excluded.last_four,created_at=excluded.created_at`,
			digest(token), actor.Identity, info.LastFour, info.CreatedAt)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.api_key.rotate", actor.Identity,
			map[string]bool{"configured": previous.Valid}, map[string]any{"configured": true, "created_at": info.CreatedAt}, nil)
	})
	return token, info, err
}

func (s Service) AuthenticateKey(ctx context.Context, header string) (string, error) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || !strings.HasPrefix(token, "clara_") || len(token) != 70 {
		return "", ErrCredentials
	}
	var account string
	err := s.DB.QueryRowContext(ctx, "SELECT account_id FROM api_keys JOIN accounts ON accounts.id=api_keys.account_id WHERE digest=? AND accounts.disabled=0", digest(token)).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrCredentials
	}
	return account, err
}

func (s Service) Sessions(ctx context.Context, account string) ([]SessionInfo, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT digest,expires_at FROM sessions WHERE account_id=? AND expires_at>? ORDER BY expires_at DESC", account, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []SessionInfo
	for rows.Next() {
		var item SessionInfo
		if err := rows.Scan(&item.ID, &item.Expires); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s Service) RevokeSession(ctx context.Context, actor audit.Actor, key string) error {
	return s.DB.Atomic(ctx, []db.Module{db.Audit}, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE digest=? AND account_id=?", key, actor.Identity)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.session.revoke", actor.Identity, map[string]bool{"active": true}, map[string]bool{"active": false}, nil)
	})
}

func (s Service) ChangePassword(ctx context.Context, account query.Account, actor audit.Actor, old, password, authorization string) error {
	release, err := passwordWork(ctx)
	if err != nil {
		return err
	}
	defer release()
	if len(old) > 1024 || len(password) < 10 || len(password) > 1024 || !VerifyPassword(account.PasswordHash, old) {
		return ErrCredentials
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	token, _ := strings.CutPrefix(authorization, "Bearer ")
	return s.DB.Atomic(ctx, []db.Module{db.Audit}, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE accounts SET password_hash=? WHERE id=? AND password_hash=?", hash, account.ID, account.PasswordHash)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCredentials
		}
		result, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE account_id=? AND digest<>?", account.ID, digest(token))
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "account.password.change", account.ID, nil, nil, map[string]int64{"revoked_sessions": count})
	})
}
