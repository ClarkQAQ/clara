package personalapi

import (
	"context"

	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/subscriptions"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func (s PersonalAPI) ListAgentTicks(ctx context.Context, req *connect.Request[v1.ListAgentTicksRequest]) (*connect.Response[v1.ListAgentTicksResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	status, err := s.Agents.Subscriptions.ListFiltered(ctx, account.ID, req.Msg.Before, req.Msg.Status, req.Msg.HideScheduled)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := &v1.ListAgentTicksResponse{IntervalMs: status.Interval.Milliseconds(), Paused: status.Paused, Running: status.Running,
		Disabled: status.Disabled, NextAt: status.NextAt, NextBefore: status.NextBefore}
	if len(status.Runs) == 0 {
		return connect.NewResponse(result), nil
	}
	runIDs := make([]string, 0, len(status.Runs))
	runs := make(map[string]*v1.AgentTickRun, len(status.Runs))
	for _, run := range status.Runs {
		item := &v1.AgentTickRun{Id: run.ID, Trigger: run.Trigger, State: run.State, Reason: run.Reason, Checked: uint32(run.Checked),
			ScheduledAt: run.ScheduledAt, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
			OrganizationState: run.OrganizationState, OrganizationSummary: run.OrganizationSummary,
			OrganizationReason: run.OrganizationReason}
		runIDs = append(runIDs, run.ID)
		runs[run.ID] = item
		result.Runs = append(result.Runs, item)
	}
	rows, err := s.Auth.DB.Message.Query().Where(message.TurnIDIn(runIDs...), message.SendKeyEQ(""), message.RoleEQ("assistant"),
		message.HasConversationWith(conversation.AccountIDEQ(account.ID), conversation.KindEQ(conversation.KindClara))).
		Select(message.FieldTurnID, message.FieldKey, message.FieldChannelLabel, message.FieldDeliveryState).Order(message.ByID()).All(ctx)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	for _, row := range rows {
		item := runs[row.TurnID]
		item.Deliveries = append(item.Deliveries, &v1.AgentTickDelivery{MessageId: row.Key, Channel: row.ChannelLabel, State: row.DeliveryState})
	}
	return connect.NewResponse(result), nil
}

func asTickSubscription(value subscriptions.TickSubscription) *v1.TickSubscription {
	return &v1.TickSubscription{Id: value.ID, Target: value.Target, LastCheckedAt: value.LastCheckedAt}
}

func (s PersonalAPI) ListTickSubscriptions(ctx context.Context, req *connect.Request[v1.ListTickSubscriptionsRequest]) (*connect.Response[v1.ListTickSubscriptionsResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ListTickSubscriptionsResponse, error) {
		values, err := s.Agents.Subscriptions.ListSubscriptions(ctx, accountID)
		result := &v1.ListTickSubscriptionsResponse{}
		result.Subscriptions = endpoint.AppendMapped(result.Subscriptions, values, asTickSubscription)
		return result, err
	})
}

func (s PersonalAPI) PutTickSubscription(ctx context.Context, req *connect.Request[v1.PutTickSubscriptionRequest]) (*connect.Response[v1.PutTickSubscriptionResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.PutTickSubscriptionResponse, error) {
		value, err := s.Agents.Subscriptions.PutSubscription(ctx, accountID, subscriptions.TickSubscription{ID: req.Msg.Id, Target: req.Msg.Target})
		return &v1.PutTickSubscriptionResponse{Subscription: asTickSubscription(value)}, err
	})
}

func (s PersonalAPI) DeleteTickSubscription(ctx context.Context, req *connect.Request[v1.DeleteTickSubscriptionRequest]) (*connect.Response[v1.DeleteTickSubscriptionResponse], error) {
	return endpoint.AccountAction[v1.DeleteTickSubscriptionResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Subscriptions.DeleteSubscription(ctx, accountID, req.Msg.Id)
	})
}
