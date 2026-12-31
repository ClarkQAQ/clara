package audit

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/auditentry"
	"clara/internal/selected/account/cloud/profiles"
	store "clara/internal/store/cloud"
	entsql "entgo.io/ent/dialect/sql"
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

type Filter struct {
	From, Until, Before int64
	Actor, Action       string
}

func Record(ctx context.Context, tx *ent.Tx, actor Actor, action, target string, before, after, details any) error {
	var payload [3]json.RawMessage
	for idx, value := range []any{before, after, details} {
		if value != nil {
			data, err := json.Marshal(value)
			if err != nil {
				return err
			}
			payload[idx] = data
		}
	}
	if actor.Origin == "" {
		actor.Origin = actor.Identity
	}
	client, err := securityClient(ctx, tx, actor, action, target)
	if err != nil {
		return err
	}
	ids := []string{actor.Origin, actor.Identity}
	targetAccount := ""
	if strings.HasPrefix(action, "account.") {
		targetAccount = target
		ids = append(ids, targetAccount)
	}
	accounts, err := tx.Account.Query().Where(account.IDIn(ids...)).
		Select(account.FieldID, account.FieldDisplayName, account.FieldEmail, account.FieldNostrPubkey).All(ctx)
	if err != nil {
		return err
	}
	labels := make(map[string]string, len(accounts))
	for _, value := range accounts {
		labels[value.ID] = profiles.AccountLabel(value.ID, value.DisplayName, value.Email, value.NostrPubkey)
	}
	create := tx.AuditEntry.Create().SetActorID(actor.Origin).SetIdentityID(actor.Identity).
		SetAction(action).SetTargetID(target).SetCreatedAt(time.Now().UnixMilli()).
		SetActorName(labels[actor.Origin]).SetIdentityName(labels[actor.Identity]).SetTargetName(labels[targetAccount]).
		SetClientType(client.Type).SetBrowser(client.Browser).SetPlatform(client.Platform).SetDeviceName(client.DeviceName)
	if payload[0] != nil {
		create.SetBeforeJSON(payload[0])
	}
	if payload[1] != nil {
		create.SetAfterJSON(payload[1])
	}
	if payload[2] != nil {
		create.SetDetailsJSON(payload[2])
	}
	return create.Exec(ctx)
}

func Prune(ctx context.Context, db *store.Store) error {
	return db.Write(ctx, func(tx *ent.Tx) error {
		settings, err := db.LockAuditSettings(ctx, tx)
		if err != nil {
			return err
		}
		cutoff := time.Now().UnixMilli() - settings.Days*86400000
		_, err = tx.AuditEntry.Delete().Where(auditentry.CreatedAtLT(cutoff)).Exec(ctx)
		return err
	})
}

func Entries(ctx context.Context, db *store.Store, filter Filter, limit int, visit func(Entry) error) error {
	if limit == 0 {
		return nil
	}
	return db.Read(ctx, func(tx *ent.Tx) error {
		query := tx.AuditEntry.Query().Where(auditentry.CreatedAtGTE(filter.From)).
			Order(auditentry.ByID(entsql.OrderDesc()))
		if filter.Until != 0 {
			query.Where(auditentry.CreatedAtLT(filter.Until))
		}
		if filter.Actor != "" {
			query.Where(auditentry.Or(auditentry.ActorIDEQ(filter.Actor), auditentry.IdentityIDEQ(filter.Actor)))
		}
		if filter.Action != "" {
			query.Where(auditentry.ActionEQ(filter.Action))
		}
		cursor := filter.Before
		for remaining := limit; remaining != 0; {
			pageSize := 256
			if remaining > 0 {
				pageSize = min(remaining, pageSize)
			}
			page := query.Clone().Limit(pageSize)
			if cursor != 0 {
				page.Where(auditentry.IDLT(cursor))
			}
			rows, err := page.All(ctx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := visit(Entry{
					Sequence: row.ID, Actor: row.ActorID, Identity: row.IdentityID,
					Action: row.Action, Target: row.TargetID, At: row.CreatedAt,
					Before: row.BeforeJSON, After: row.AfterJSON, Details: row.DetailsJSON,
					Result: "succeeded", ActorName: row.ActorName, IdentityName: row.IdentityName, TargetName: row.TargetName,
				}); err != nil {
					return err
				}
				cursor = row.ID
			}
			if len(rows) < pageSize {
				return nil
			}
			if remaining > 0 {
				remaining -= len(rows)
			}
		}
		return nil
	})
}
