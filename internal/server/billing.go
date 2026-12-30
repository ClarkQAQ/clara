package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"clara/internal/agent/host"
	"clara/internal/billing"
	"clara/internal/requestlog"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

const (
	unlimitedSubscriptionDuration = "unlimited"
	monthlySubscriptionDuration   = "monthly"
)

func subscriptionTerm(duration time.Duration, monthly bool) string {
	if monthly {
		return monthlySubscriptionDuration
	}
	if duration == 0 {
		return unlimitedSubscriptionDuration
	}
	return duration.String()
}

func subscriptionOverride(term string) (time.Duration, error) {
	switch term {
	case "", monthlySubscriptionDuration, unlimitedSubscriptionDuration:
		return 0, nil
	default:
		return parseRuntimeDuration(term, "subscription_duration")
	}
}

func (s *Server) billingService() billing.Service {
	if s.Billing != nil {
		return *s.Billing
	}
	return billing.Service{DB: s.Auth.DB, Settings: s.Auth.Settings, Debug: s.Auth.Config.PaymentDebugEnabled, Currency: strings.ToUpper(strings.TrimSpace(s.Auth.Config.BillingCurrency))}
}

func (s *Server) GetMyBillingOverview(ctx context.Context, req *connect.Request[v1.GetMyBillingOverviewRequest]) (*connect.Response[v1.GetMyBillingOverviewResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	overview, err := s.billingService().Overview(ctx, account.ID)
	if err != nil {
		return nil, s.billingError(ctx, err)
	}
	out := asBillingOverview(overview)
	if err := s.publicToolRights(ctx, out.Rights); err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return privateBillingResponse(&v1.GetMyBillingOverviewResponse{Overview: out}), nil
}

func (s *Server) GetAccountBilling(ctx context.Context, req *connect.Request[v1.GetAccountBillingRequest]) (*connect.Response[v1.GetAccountBillingResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	overview, err := s.billingService().Overview(ctx, req.Msg.AccountId)
	if err != nil {
		return nil, s.billingError(ctx, err)
	}
	out := asAdminBillingOverview(overview)
	if err := s.publicToolRights(ctx, out.Billing.Rights); err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return privateBillingResponse(&v1.GetAccountBillingResponse{Overview: out}), nil
}

func (s *Server) UpdateAccountBilling(ctx context.Context, req *connect.Request[v1.UpdateAccountBillingRequest]) (*connect.Response[v1.UpdateAccountBillingResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg
	duration, err := subscriptionOverride(input.Duration)
	if err != nil {
		return nil, connectError(connect.CodeInvalidArgument, err)
	}
	overview, err := s.billingService().UpdateAccount(ctx, actor, input.AccountId, billing.AccountUpdate{
		IdempotencyKey: input.IdempotencyKey, Operation: input.Operation, TierID: input.TierId,
		Duration: duration, BalanceDelta: input.BalanceDelta,
		Permanent: input.Duration == unlimitedSubscriptionDuration, Monthly: input.Duration == monthlySubscriptionDuration,
	})
	if err != nil {
		return nil, s.billingError(ctx, err)
	}
	if s.Agents != nil && input.Operation != "" {
		s.Agents.NotifyLimitsChanged()
	}
	out := asAdminBillingOverview(overview)
	if err := s.publicToolRights(ctx, out.Billing.Rights); err != nil {
		return nil, s.rpcError(ctx, err)
	}
	return privateBillingResponse(&v1.UpdateAccountBillingResponse{Overview: out}), nil
}

func (s *Server) ListMyRequestLogs(ctx context.Context, req *connect.Request[v1.ListMyRequestLogsRequest]) (*connect.Response[v1.ListMyRequestLogsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg.GetFilter()
	filter := requestlog.Filter{
		HistoryOnly: req.Msg.HistoryOnly,
		From:        input.GetFrom(), Until: input.GetUntil(), Model: input.GetModel(), State: input.GetState(), Source: input.GetSource(), Kind: input.GetKind(),
	}
	switch filter.Source {
	case "", "agent", "api", "tool", "other":
	default:
		return nil, s.rpcError(ctx, host.ErrInvalid)
	}
	if err := prepareRequestLogFilter(&filter, req.Msg.Before, req.Msg.Timezone, req.Msg.CalendarEnd); err != nil {
		return nil, s.rpcError(ctx, err)
	}
	data, err := requestlog.New(s.Auth.DB).SnapshotAccount(ctx, account.ID, filter, req.Msg.Before)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	msg := &v1.ListMyRequestLogsResponse{NextBefore: data.Next}
	if !filter.HistoryOnly {
		msg.Stats = asRequestStats(data)
	}
	for _, entry := range data.Running {
		msg.Running = append(msg.Running, asMyRequestLog(entry))
	}
	for _, entry := range data.Entries {
		msg.Entries = append(msg.Entries, asMyRequestLog(entry))
	}
	return privateBillingResponse(msg), nil
}

func privateBillingResponse[T any](msg *T) *connect.Response[T] {
	response := connect.NewResponse(msg)
	response.Header().Set("Cache-Control", "no-store")
	return response
}

func billingAccountLabels[T interface{ GetAccountId() string }](ctx context.Context, s *Server, rows []T) (map[string]string, error) {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.GetAccountId()
	}
	return s.accountLabels(ctx, ids)
}

func asMyRequestLog(entry requestlog.Entry) *v1.MyRequestLog {
	input, output, cacheHitRate, quantity := requestlog.LoggedUsage(entry.Usage)
	msg := &v1.MyRequestLog{
		Sequence: entry.Sequence, Alias: entry.Alias, Source: requestlog.SourceOfProtocol(entry.Protocol), State: entry.State,
		StartedAt: entry.Started, FinishedAt: entry.Finished, InputTokens: input, OutputTokens: output, CacheHitRate: cacheHitRate,
		Kind: entry.Kind, Quantity: quantity,
	}
	if entry.BalanceAmount != nil && *entry.BalanceAmount != "0" {
		msg.BalanceAmount, msg.BillingCurrency = entry.BalanceAmount, entry.BillingCurrency
	}
	return msg
}

func asBillingOverview(value billing.Overview) *v1.BillingOverview {
	result := &v1.BillingOverview{ContainersJson: wireContainerPolicy(value.Containers, false), Currency: value.Currency, Balance: value.Balance, Rights: asBillingRights(value.Rights)}
	asSubscription := func(current *billing.Subscription) *v1.BillingSubscription {
		if current == nil {
			return nil
		}
		return &v1.BillingSubscription{
			Name: current.TierName, TierId: current.TierID, BalanceOnly: current.BalanceOnly, StartsAt: current.StartsAt, EndsAt: current.EndsAt, Unlimited: current.Unlimited, Active: current.Active, Monthly: current.Monthly,
		}
	}
	result.Subscription = asSubscription(value.Subscription)
	result.DefaultPlan = asSubscription(value.DefaultPlan)
	current := result.Subscription
	if result.DefaultPlan != nil {
		current = result.DefaultPlan
	}
	for _, window := range value.Windows {
		current.Windows = append(current.Windows, &v1.BillingQuotaWindow{
			Name: window.Name, RemainingPercent: window.RemainingPercent, ResetsAt: window.ResetsAt,
		})
	}
	return result
}

func asAdminBillingOverview(value billing.Overview) *v1.AdminBillingOverview {
	result := &v1.AdminBillingOverview{Billing: asBillingOverview(value)}
	if current := value.Subscription; current != nil {
		result.SubscriptionId, result.TierId = current.ID, current.TierID
		result.DefaultDuration = subscriptionTerm(current.DefaultDuration, current.Monthly)
	}
	for _, window := range value.Windows {
		result.Windows = append(result.Windows, &v1.AdminQuotaWindowState{
			Id: window.ID, Name: window.Name, Amount: window.Amount, Used: window.Used, Remaining: window.Remaining,
			Period: window.Period.String(), NextPeriod: window.NextPeriod.String(),
		})
	}
	return result
}

func (s *Server) billingError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, billing.ErrCatalogChanged):
		return connectError(connect.CodeAborted, err)
	case errors.Is(err, billing.ErrInvalid):
		return connectError(connect.CodeInvalidArgument, err)
	case errors.Is(err, billing.ErrConflict), errors.Is(err, billing.ErrSubscription), errors.Is(err, billing.ErrCurrency):
		return connectError(connect.CodeFailedPrecondition, err)
	default:
		return s.rpcError(ctx, err)
	}
}
