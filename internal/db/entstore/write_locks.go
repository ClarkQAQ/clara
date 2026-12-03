package entstore

import (
	"context"

	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/auditsetting"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/installation"
	"clara/internal/db/ent/requestsetting"
	"entgo.io/ent/dialect"
)

func (s *Store) LockInstallation(ctx context.Context, tx *ent.Tx) error {
	query := tx.Installation.Query().Where(installation.IDEQ(installationID))
	if s.dialect == dialect.Postgres {
		query.ForUpdate()
	}
	_, err := query.OnlyID(ctx)
	return err
}

func (s *Store) LockAccount(ctx context.Context, tx *ent.Tx, id string) (*ent.Account, error) {
	query := tx.Account.Query().Where(account.IDEQ(id))
	if s.dialect == dialect.Postgres {
		query.ForUpdate()
	}
	return query.Only(ctx)
}

func (s *Store) LockConversation(ctx context.Context, tx *ent.Tx, id string) (*ent.Conversation, error) {
	query := tx.Conversation.Query().Where(conversation.IDEQ(id))
	if s.dialect == dialect.Postgres {
		query.ForUpdate()
	}
	return query.Only(ctx)
}

func (s *Store) LockRequestSettings(ctx context.Context, tx *ent.Tx) (*ent.RequestSetting, error) {
	query := tx.RequestSetting.Query().Where(requestsetting.IDEQ(1))
	if s.dialect == dialect.Postgres {
		query.ForUpdate()
	}
	return query.Only(ctx)
}

func (s *Store) LockAuditSettings(ctx context.Context, tx *ent.Tx) (*ent.AuditSetting, error) {
	query := tx.AuditSetting.Query().Where(auditsetting.IDEQ(1))
	if s.dialect == dialect.Postgres {
		query.ForUpdate()
	}
	return query.Only(ctx)
}
