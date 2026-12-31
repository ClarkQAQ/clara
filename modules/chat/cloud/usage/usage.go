package usage

import (
	"context"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontextrunusage"
	"clara/ent/cloud/run"
	"clara/ent/cloud/usagemonth"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

func billingMonth() string { return time.Now().UTC().Format("2006-01") }

func MonthUsage(ctx context.Context, client *ent.Client, account string) (int64, error) {
	value, err := client.UsageMonth.Query().Where(usagemonth.AccountIDEQ(account), usagemonth.MonthEQ(billingMonth())).Only(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return value.Tokens, nil
}

func (s *Service) Read(ctx context.Context, account string) (int64, int64, error) {
	tokens, err := MonthUsage(ctx, s.DB.Client, account)
	if err != nil {
		return 0, 0, err
	}
	bytes, err := s.Blobs.Usage(ctx, account)
	return tokens, bytes, err
}

func totalUsageTokens(usage model.Usage) int64 {
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	return usage.InputTokens + usage.OutputTokens + usage.CacheReadTokens
}

func RecordUsage(ctx context.Context, tx *ent.Tx, account string, usage model.Usage) error {
	count := totalUsageTokens(usage)
	if count <= 0 {
		return nil
	}
	return tx.UsageMonth.Create().SetAccountID(account).SetMonth(billingMonth()).SetTokens(count).
		OnConflictColumns(usagemonth.FieldAccountID, usagemonth.FieldMonth).
		Update(func(update *ent.UsageMonthUpsert) { update.AddTokens(count) }).Exec(ctx)
}

type ContextUsage struct {
	RunID, State                           string
	FinishedAt, Calls, ReportedCalls       int64
	InputTokens, OutputTokens, TotalTokens int64
	CacheReadTokens, CacheReportedCalls    int64
}

func RecordContextUsage(ctx context.Context, tx *ent.Tx, j turnstate.Job, usage model.Usage) error {
	count := totalUsageTokens(usage)
	input := usage.InputTokens + usage.CacheReadTokens
	cacheReported := usage.CacheReadReported || usage.CacheReadTokens > 0
	reported := host.Flag(count > 0 || cacheReported)
	cacheCalls := host.Flag(cacheReported)
	return tx.AgentContextRunUsage.Create().SetConversationID(j.Conversation).SetRunID(j.Turn).SetCalls(1).
		SetReportedCalls(reported).SetInputTokens(input).SetOutputTokens(usage.OutputTokens).SetTotalTokens(count).
		SetCacheReadTokens(usage.CacheReadTokens).SetCacheReportedCalls(cacheCalls).
		OnConflictColumns(agentcontextrunusage.FieldConversationID, agentcontextrunusage.FieldRunID).
		Update(func(update *ent.AgentContextRunUsageUpsert) {
			update.AddCalls(1).AddReportedCalls(reported).AddInputTokens(input).AddOutputTokens(usage.OutputTokens).
				AddTotalTokens(count).AddCacheReadTokens(usage.CacheReadTokens).AddCacheReportedCalls(cacheCalls)
		}).Exec(ctx)
}

func ReadLatestContextUsage(ctx context.Context, client *ent.Client, conversation string) (*ContextUsage, error) {
	chat, err := client.Conversation.Get(ctx, conversation)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	latest, err := client.Run.Query().Where(run.ConversationIDEQ(conversation), run.BackgroundTickEQ(false),
		run.SequenceGT(chat.ContextFloor), run.FinishedAtGT(0)).
		Order(ent.Desc(run.FieldFinishedAt, run.FieldSequence)).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value := &ContextUsage{RunID: latest.ID, State: string(latest.State), FinishedAt: latest.FinishedAt}
	row, err := client.AgentContextRunUsage.Query().Where(agentcontextrunusage.ConversationIDEQ(conversation),
		agentcontextrunusage.RunIDEQ(latest.ID)).Only(ctx)
	if ent.IsNotFound(err) {
		return value, nil
	}
	if err != nil {
		return nil, err
	}
	value.Calls, value.ReportedCalls = row.Calls, row.ReportedCalls
	value.InputTokens, value.OutputTokens, value.TotalTokens = row.InputTokens, row.OutputTokens, row.TotalTokens
	value.CacheReadTokens, value.CacheReportedCalls = row.CacheReadTokens, row.CacheReportedCalls
	return value, nil
}
