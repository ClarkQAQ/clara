package server

import (
	"context"

	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/internal/agent/subscriptions"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) ListAgentTicks(ctx context.Context, req *connect.Request[v1.ListAgentTicksRequest]) (*connect.Response[v1.ListAgentTicksResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	status, err := s.Agents.Subscriptions.ListFiltered(ctx, account.ID, req.Msg.Before, req.Msg.Status, req.Msg.HideScheduled)
	if err != nil {
		return nil, s.rpcError(ctx, err)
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
		return nil, s.rpcError(ctx, err)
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

func (s *Server) ListTickSubscriptions(ctx context.Context, req *connect.Request[v1.ListTickSubscriptionsRequest]) (*connect.Response[v1.ListTickSubscriptionsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	values, err := s.Agents.Subscriptions.ListSubscriptions(ctx, account.ID)
	result := &v1.ListTickSubscriptionsResponse{}
	for _, value := range values {
		result.Subscriptions = append(result.Subscriptions, asTickSubscription(value))
	}
	return response(result, s.rpcError(ctx, err))
}

func (s *Server) PutTickSubscription(ctx context.Context, req *connect.Request[v1.PutTickSubscriptionRequest]) (*connect.Response[v1.PutTickSubscriptionResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Agents.Subscriptions.PutSubscription(ctx, account.ID, subscriptions.TickSubscription{ID: req.Msg.Id, Target: req.Msg.Target})
	return response(&v1.PutTickSubscriptionResponse{Subscription: asTickSubscription(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteTickSubscription(ctx context.Context, req *connect.Request[v1.DeleteTickSubscriptionRequest]) (*connect.Response[v1.DeleteTickSubscriptionResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.Subscriptions.DeleteSubscription(ctx, account.ID, req.Msg.Id)
	return response(&v1.DeleteTickSubscriptionResponse{}, s.rpcError(ctx, err))
}
