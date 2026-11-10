package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"clara-cloud/internal/db"
)

type Actor struct {
	Origin   string
	Identity string
}

type Entry struct {
	Sequence     int64           `json:"sequence"`
	Actor        string          `json:"actor"`
	Identity     string          `json:"identity"`
	Action       string          `json:"action"`
	Target       string          `json:"target"`
	At           int64           `json:"created_at"`
	Before       json.RawMessage `json:"before,omitempty"`
	After        json.RawMessage `json:"after,omitempty"`
	Details      json.RawMessage `json:"details,omitempty"`
	Result       string          `json:"result"`
	ActorName    string          `json:"actor_name,omitempty"`
	IdentityName string          `json:"identity_name,omitempty"`
	TargetName   string          `json:"target_name,omitempty"`
}

func Record(ctx context.Context, tx *sql.Tx, actor Actor, action, target string, before, after, details any) error {
	values := make([]any, 0, 3)
	for _, value := range []any{before, after, details} {
		if value == nil {
			values = append(values, nil)
			continue
		}
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		values = append(values, string(data))
	}
	if actor.Origin == "" {
		actor.Origin = actor.Identity
	}
	targetAccount := ""
	if strings.HasPrefix(action, "account.") {
		targetAccount = target
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO audit.audit_entries(
 actor_id,identity_id,action,target_id,created_at,before_json,after_json,details_json,actor_name,identity_name,target_name)
 VALUES(?,?,?,?,?,?,?,?,
 coalesce((SELECT coalesce(nullif(display_name,''),email) FROM accounts WHERE id=?),''),
 coalesce((SELECT coalesce(nullif(display_name,''),email) FROM accounts WHERE id=?),''),
 coalesce((SELECT coalesce(nullif(display_name,''),email) FROM accounts WHERE id=?),''))`,
		actor.Origin, actor.Identity, action, target, time.Now().UnixMilli(), values[0], values[1], values[2],
		actor.Origin, actor.Identity, targetAccount)
	return err
}

func Prune(ctx context.Context, store *db.Store) error {
	_, err := store.For(db.Audit).ExecContext(ctx, `DELETE FROM audit_entries WHERE created_at < ? - (SELECT days FROM audit_settings)*86400000`, time.Now().UnixMilli())
	return err
}

type Filter struct {
	From, Until, Before int64
	Actor, Action       string
}

func Entries(ctx context.Context, store *db.Store, f Filter, limit int, visit func(Entry) error) error {
	rows, err := store.For(db.Audit).QueryContext(ctx, `SELECT sequence,actor_id,identity_id,action,target_id,created_at,
	coalesce(before_json,''),coalesce(after_json,''),coalesce(details_json,''),actor_name,identity_name,target_name FROM audit_entries
	WHERE created_at>=? AND (?=0 OR created_at<?) AND (?=0 OR sequence<?)
	AND (?='' OR actor_id=? OR identity_id=?) AND (?='' OR action=?) ORDER BY sequence DESC LIMIT ?`,
		f.From, f.Until, f.Until, f.Before, f.Before, f.Actor, f.Actor, f.Actor, f.Action, f.Action, limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		e := Entry{Result: "succeeded"}
		var before, after, details string
		if err := rows.Scan(&e.Sequence, &e.Actor, &e.Identity, &e.Action, &e.Target, &e.At, &before, &after, &details, &e.ActorName, &e.IdentityName, &e.TargetName); err != nil {
			return err
		}
		e.Before, e.After, e.Details = json.RawMessage(before), json.RawMessage(after), json.RawMessage(details)
		if err := visit(e); err != nil {
			return err
		}
	}
	return rows.Err()
}
