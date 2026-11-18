package agent

import (
	"context"
	"database/sql"
	"errors"
	"time"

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
	bytes, err = s.Blobs.Usage(ctx, account)
	return tokens, bytes, err
}

func totalUsageTokens(usage model.Usage) int64 {
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	return usage.InputTokens + usage.OutputTokens + usage.CacheReadTokens
}

func recordUsage(ctx context.Context, connection query.DBTX, account string, usage model.Usage) error {
	count := totalUsageTokens(usage)
	if count <= 0 {
		return nil
	}
	return query.New(connection).RecordAgentMonthUsage(ctx, query.RecordAgentMonthUsageParams{AccountID: account, Month: billingMonth(), Tokens: count})
}

type ContextUsage struct {
	RunID, State                           string
	FinishedAt, Calls, ReportedCalls       int64
	InputTokens, OutputTokens, TotalTokens int64
	CacheReadTokens, CacheReportedCalls    int64
}

func recordContextUsage(ctx context.Context, tx *sql.Tx, j job, usage model.Usage) error {
	count := totalUsageTokens(usage)
	cacheReported := usage.CacheReadReported || usage.CacheReadTokens > 0
	return query.New(tx).AddAgentContextUsage(ctx, query.AddAgentContextUsageParams{
		ConversationID: j.conversation, RunID: j.turn,
		ReportedCalls: flag(count > 0 || cacheReported),
		InputTokens:   usage.InputTokens + usage.CacheReadTokens,
		OutputTokens:  usage.OutputTokens, TotalTokens: count,
		CacheReadTokens: usage.CacheReadTokens, CacheReportedCalls: flag(cacheReported),
	})
}

func readLatestContextUsage(ctx context.Context, q *query.Queries, conversation string) (*ContextUsage, error) {
	row, err := q.LatestAgentContextUsage(ctx, conversation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value := ContextUsage(row)
	return &value, nil
}
