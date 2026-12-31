// Package billing provides account-scoped billing and request history tools.
package billing

import (
	"context"
	"encoding/json"

	wallet "clara/internal/selected/billing/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/pkg/tool"
)

type usage func(context.Context, string) (int64, int64, error)
type overview struct {
	Plan          wallet.Overview `json:"plan"`
	MonthlyTokens int64           `json:"monthly_tokens"`
	StorageUsed   int64           `json:"storage_used_bytes"`
}
type filter struct {
	From   int64  `json:"from,omitempty" description:"Start time in Unix milliseconds."`
	Until  int64  `json:"until,omitempty" description:"End time in Unix milliseconds."`
	Before int64  `json:"before,omitempty" description:"Use next_before from the previous page."`
	Model  string `json:"model,omitempty"`
	Kind   string `json:"kind,omitempty"`
	State  string `json:"state,omitempty"`
	Source string `json:"source,omitempty" enum:"agent,api,tool,other"`
}
type record struct {
	Sequence      int64           `json:"sequence"`
	Model         string          `json:"model"`
	Source        string          `json:"source"`
	Kind          string          `json:"kind"`
	State         string          `json:"state"`
	Started       int64           `json:"started_at"`
	Finished      int64           `json:"finished_at,omitempty"`
	Usage         json.RawMessage `json:"usage,omitempty"`
	Currency      string          `json:"currency"`
	CacheHitRate  *float64        `json:"cache_hit_rate,omitempty"`
	BalanceAmount *string         `json:"balance_amount,omitempty"`
}
type history struct {
	Requests []record `json:"requests"`
	Next     int64    `json:"next_before,omitempty"`
}

func Tools(account string, service wallet.Service, read usage) []tool.Tool {
	return []tool.Tool{
		tool.Func(tool.Definition{Name: "clara__billing__read", Description: "Read current plan, expiration, rights, balance, quota windows, remaining percentages, reset times, storage and monthly UTC token use.", Effects: []tool.Effect{tool.EffectRead}, OutputSchema: tool.ResultSchema[overview]()}, func(ctx context.Context, _ struct{}) (tool.Result, error) {
			plan, err := service.Overview(ctx, account)
			if err != nil {
				return tool.Result{}, err
			}
			tokens, size, err := read(ctx, account)
			if err != nil {
				return tool.Result{}, err
			}
			return tool.JSONResult(overview{plan, tokens, size})
		}),
		tool.Func(tool.Definition{Name: "clara__billing__list_requests", Description: "Page through account requests, usage, cache_hit_rate (fraction), tool quantities and actual balance_amount debits. Pass next_before as before to continue.", Effects: []tool.Effect{tool.EffectRead}, OutputSchema: tool.ResultSchema[history]()}, func(ctx context.Context, in filter) (tool.Result, error) {
			page, err := requestlog.New(service.DB).SnapshotAccount(ctx, account, requestlog.Filter{From: in.From, Until: in.Until, Model: in.Model, Kind: in.Kind, State: in.State, Source: in.Source, HistoryOnly: in.Before != 0, OmitStatistics: true}, in.Before)
			if err != nil {
				return tool.Result{}, err
			}
			out := history{Requests: []record{}, Next: page.Next}
			for _, r := range append(page.Running, page.Entries...) {
				_, _, rate, _ := requestlog.LoggedUsage(r.Usage)
				out.Requests = append(out.Requests, record{
					Sequence: r.Sequence, Model: r.Alias, Source: requestlog.SourceOfProtocol(r.Protocol), Kind: r.Kind,
					State: r.State, Started: r.Started, Finished: r.Finished, Usage: r.Usage, Currency: r.BillingCurrency,
					CacheHitRate: rate, BalanceAmount: r.BalanceAmount,
				})
			}
			return tool.JSONResult(out)
		}),
	}
}
