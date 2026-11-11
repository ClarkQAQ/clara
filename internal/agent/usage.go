package agent

import (
	"context"
	"time"

	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
)

func billingMonth() string { return time.Now().UTC().Format("2006-01") }

func monthUsage(ctx context.Context, connection query.DBTX, account string) (int64, error) {
	return query.New(connection).AgentMonthUsage(ctx, query.AgentMonthUsageParams{AccountID: account, Month: billingMonth()})
}

func (s *Service) Usage(ctx context.Context, account string) (int64, int64, error) {
	tokens, err := monthUsage(ctx, s.DB, account)
	if err != nil {
		return 0, 0, err
	}
	var bytes int64
	bytes, err = s.DB.For(db.Files).Q.AgentFileUsage(ctx, account)
	return tokens, bytes, err
}

func recordUsage(ctx context.Context, connection query.DBTX, account string, usage model.Usage) error {
	count := usage.TotalTokens
	if count <= 0 {
		count = usage.InputTokens + usage.OutputTokens + usage.CacheReadTokens
	}
	if count <= 0 {
		return nil
	}
	return query.New(connection).RecordAgentMonthUsage(ctx, query.RecordAgentMonthUsageParams{AccountID: account, Month: billingMonth(), Tokens: count})
}
