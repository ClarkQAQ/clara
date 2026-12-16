package server

import (
	"context"

	"clara/internal/agent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/message"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) ListAgentTicks(ctx context.Context, req *connect.Request[v1.ListAgentTicksRequest]) (*connect.Response[v1.ListAgentTicksResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	status, err := s.Agents.ListFilteredAgentTicks(ctx, account.ID, req.Msg.Before, req.Msg.Status, req.Msg.HideScheduled)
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
	var legacyIDs []string
	legacyRuns := make(map[string]*v1.AgentTickRun)
	for _, run := range status.Runs {
		item := &v1.AgentTickRun{Id: run.ID, Trigger: run.Trigger, State: run.State, Reason: run.Reason, Checked: uint32(run.Checked),
			ScheduledAt: run.ScheduledAt, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
			OrganizationState: run.OrganizationState, OrganizationSummary: run.OrganizationSummary,
			OrganizationReason: run.OrganizationReason, WebReason: run.WebReason}
		for _, value := range run.Findings {
			item.Findings = append(item.Findings, &v1.AgentTickFinding{Title: value.Title, Summary: value.Summary, Url: value.URL})
		}
		runIDs = append(runIDs, run.ID)
		runs[run.ID] = item
		if run.MessageID != "" {
			legacyIDs = append(legacyIDs, run.MessageID)
			legacyRuns[run.MessageID] = item
		}
		result.Runs = append(result.Runs, item)
	}
	posted := message.And(message.TurnIDNEQ(""), message.TurnIDIn(runIDs...))
	if len(legacyIDs) > 0 {
		posted = message.Or(posted, message.And(message.TurnIDEQ(""), message.KeyIn(legacyIDs...)))
	}
	rows, err := s.Auth.DB.Message.Query().Where(posted, message.SendKeyEQ(""), message.RoleEQ("assistant"),
		message.HasConversationWith(conversation.AccountIDEQ(account.ID), conversation.KindEQ(conversation.KindClara))).
		Select(message.FieldTurnID, message.FieldKey, message.FieldChannelLabel, message.FieldDeliveryState).Order(message.ByID()).All(ctx)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	for _, row := range rows {
		item := runs[row.TurnID]
		if row.TurnID == "" {
			item = legacyRuns[row.Key]
			item.NotificationChannel, item.NotificationState = row.ChannelLabel, row.DeliveryState
		}
		item.Deliveries = append(item.Deliveries, &v1.AgentTickDelivery{MessageId: row.Key, Channel: row.ChannelLabel, State: row.DeliveryState})
	}
	return connect.NewResponse(result), nil
}

func asTickSubscription(value agent.TickSubscription) *v1.TickSubscription {
	return &v1.TickSubscription{Id: value.ID, Target: value.Target, LastCheckedAt: value.LastCheckedAt}
}

func (s *Server) ListTickSubscriptions(ctx context.Context, req *connect.Request[v1.ListTickSubscriptionsRequest]) (*connect.Response[v1.ListTickSubscriptionsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	values, err := s.Agents.ListTickSubscriptions(ctx, account.ID)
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
	value, err := s.Agents.PutTickSubscription(ctx, account.ID, agent.TickSubscription{ID: req.Msg.Id, Target: req.Msg.Target})
	return response(&v1.PutTickSubscriptionResponse{Subscription: asTickSubscription(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteTickSubscription(ctx context.Context, req *connect.Request[v1.DeleteTickSubscriptionRequest]) (*connect.Response[v1.DeleteTickSubscriptionResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.DeleteTickSubscription(ctx, account.ID, req.Msg.Id)
	return response(&v1.DeleteTickSubscriptionResponse{}, s.rpcError(ctx, err))
}
