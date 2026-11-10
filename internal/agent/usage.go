package agent

import (
	"context"
	"database/sql"
	"time"

	"clara-cloud/internal/db"
	"clara-code/pkg/model"
)

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func billingMonth() string { return time.Now().UTC().Format("2006-01") }

func monthUsage(ctx context.Context, connection rowQuerier, account string) (int64, error) {
	var count int64
	err := connection.QueryRowContext(ctx, "SELECT coalesce((SELECT tokens FROM usage_months WHERE account_id=? AND month=?),0)", account, billingMonth()).Scan(&count)
	return count, err
}

func (s *Service) Usage(ctx context.Context, account string) (int64, int64, error) {
	tokens, err := monthUsage(ctx, s.DB, account)
	if err != nil {
		return 0, 0, err
	}
	var bytes int64
	err = s.DB.For(db.Files).QueryRowContext(ctx, "SELECT coalesce(sum(size),0) FROM files JOIN blobs USING(digest) WHERE account_id=?", account).Scan(&bytes)
	return tokens, bytes, err
}

func recordUsage(ctx context.Context, connection executor, account string, usage model.Usage) error {
	count := usage.TotalTokens
	if count <= 0 {
		count = usage.InputTokens + usage.OutputTokens + usage.CacheReadTokens
	}
	if count <= 0 {
		return nil
	}
	_, err := connection.ExecContext(ctx, `INSERT INTO usage_months(account_id,month,tokens) VALUES(?,?,?)
	ON CONFLICT(account_id,month) DO UPDATE SET tokens=usage_months.tokens+excluded.tokens`, account, billingMonth(), count)
	return err
}
