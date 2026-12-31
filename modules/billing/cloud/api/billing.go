package billingapi

import (
	"context"
	"errors"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/channels/cloud/api"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	requestlog "clara/internal/selected/observability/cloud"
	"clara/internal/selected/observability/cloud/api"
	"clara/internal/selected/settings/cloud/api"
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
		return settingsapi.ParseRuntimeDuration(term, "subscription_duration")
	}
}

func (s BillingAPI) GetMyBillingOverview(ctx context.Context, req *connect.Request[v1.GetMyBillingOverviewRequest]) (*connect.Response[v1.GetMyBillingOverviewResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	overview, err := s.BillingService().Overview(ctx, account.ID)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	out := asBillingOverview(overview)
	if err := (channelsapi.ChannelsAPI{Context: s.Context}).PublicToolRights(ctx, out.Rights); err != nil {
		return nil, s.RPCError(ctx, err)
	}
	return privateBillingResponse(&v1.GetMyBillingOverviewResponse{Overview: out}), nil
}

func (s BillingAPI) GetAccountBilling(ctx context.Context, req *connect.Request[v1.GetAccountBillingRequest]) (*connect.Response[v1.GetAccountBillingResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	overview, err := s.BillingService().Overview(ctx, req.Msg.AccountId)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	out := asAdminBillingOverview(overview)
	if err := (channelsapi.ChannelsAPI{Context: s.Context}).PublicToolRights(ctx, out.Billing.Rights); err != nil {
		return nil, s.RPCError(ctx, err)
	}
	return privateBillingResponse(&v1.GetAccountBillingResponse{Overview: out}), nil
}

func (s BillingAPI) UpdateAccountBilling(ctx context.Context, req *connect.Request[v1.UpdateAccountBillingRequest]) (*connect.Response[v1.UpdateAccountBillingResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg
	duration, err := subscriptionOverride(input.Duration)
	if err != nil {
		return nil, endpoint.ConnectError(connect.CodeInvalidArgument, err)
	}
	overview, err := s.BillingService().UpdateAccount(ctx, actor, input.AccountId, billing.AccountUpdate{
		IdempotencyKey: input.IdempotencyKey, Operation: input.Operation, TierID: input.TierId,
		Duration: duration, BalanceDelta: input.BalanceDelta,
		Permanent: input.Duration == unlimitedSubscriptionDuration, Monthly: input.Duration == monthlySubscriptionDuration,
	})
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	if s.Agents != nil && input.Operation != "" {
		s.Agents.NotifyLimitsChanged()
	}
	out := asAdminBillingOverview(overview)
	if err := (channelsapi.ChannelsAPI{Context: s.Context}).PublicToolRights(ctx, out.Billing.Rights); err != nil {
		return nil, s.RPCError(ctx, err)
	}
	return privateBillingResponse(&v1.UpdateAccountBillingResponse{Overview: out}), nil
}

func (s BillingAPI) ListMyRequestLogs(ctx context.Context, req *connect.Request[v1.ListMyRequestLogsRequest]) (*connect.Response[v1.ListMyRequestLogsResponse], error) {
	account, err := s.Account(ctx, req.Header())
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
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	if err := observabilityapi.PrepareRequestLogFilter(&filter, req.Msg.Before, req.Msg.Timezone, req.Msg.CalendarEnd); err != nil {
		return nil, s.RPCError(ctx, err)
	}
	data, err := requestlog.New(s.Auth.DB).SnapshotAccount(ctx, account.ID, filter, req.Msg.Before)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.ListMyRequestLogsResponse{NextBefore: data.Next}
	if !filter.HistoryOnly {
		msg.Stats = observabilityapi.AsRequestStats(data)
	}
	msg.Running = endpoint.AppendMapped(msg.Running, data.Running, asMyRequestLog)
	msg.Entries = endpoint.AppendMapped(msg.Entries, data.Entries, asMyRequestLog)
	return privateBillingResponse(msg), nil
}

func privateBillingResponse[T any](msg *T) *connect.Response[T] {
	response := connect.NewResponse(msg)
	response.Header().Set("Cache-Control", "no-store")
	return response
}

func billingAccountLabels[T interface{ GetAccountId() string }](ctx context.Context, s BillingAPI, rows []T) (map[string]string, error) {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.GetAccountId()
	}
	return observabilityapi.ObservabilityAPI{Context: s.Context}.AccountLabels(ctx, ids)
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

func (s BillingAPI) BillingError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, billing.ErrCatalogChanged):
		return endpoint.ConnectError(connect.CodeAborted, err)
	case errors.Is(err, billing.ErrInvalid):
		return endpoint.ConnectError(connect.CodeInvalidArgument, err)
	case errors.Is(err, billing.ErrConflict), errors.Is(err, billing.ErrSubscription), errors.Is(err, billing.ErrCurrency):
		return endpoint.ConnectError(connect.CodeFailedPrecondition, err)
	default:
		return s.RPCError(ctx, err)
	}
}
