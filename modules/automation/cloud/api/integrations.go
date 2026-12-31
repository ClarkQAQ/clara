package automationapi

import (
	"context"

	v1 "clara/internal/rpc/cloud/v1"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

type AutomationAPI struct{ *endpoint.Context }

func asAutomation(value automations.Automation) *v1.Automation {
	item := &v1.Automation{Id: value.ID, Title: value.Title, Prompt: value.Prompt, Enabled: value.Enabled}
	switch value.Kind {
	case automations.AutomationInbox:
		item.Trigger = &v1.Automation_Inbox{Inbox: &v1.AutomationInboxTrigger{}}
	case automations.AutomationIMAP:
		failure, detail := endpoint.StoredError(value.IMAPError)
		item.Trigger = &v1.Automation_Imap{Imap: &v1.AutomationImapTrigger{
			Host: value.IMAPHost, Port: uint32(value.IMAPPort), Username: value.IMAPUsername, Mailbox: value.IMAPMailbox,
			HasPassword: value.IMAPHasPassword, LastCheckedAt: value.IMAPLastCheckedAt, Error: failure, ErrorDetail: detail,
		}}
	default:
		item.Expression = value.Expression
		item.NextAt = value.Next
		item.Trigger = &v1.Automation_Cron{Cron: &v1.AutomationCronTrigger{Expression: value.Expression}}
	}
	return item
}

func (s AutomationAPI) ListAutomations(ctx context.Context, req *connect.Request[v1.ListAutomationsRequest]) (*connect.Response[v1.ListAutomationsResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ListAutomationsResponse, error) {
		values, err := s.Agents.Automation.List(ctx, accountID)
		msg := &v1.ListAutomationsResponse{}
		msg.Automations = endpoint.AppendMapped(msg.Automations, values, asAutomation)
		return msg, err
	})
}

func (s AutomationAPI) PutAutomation(ctx context.Context, req *connect.Request[v1.PutAutomationRequest]) (*connect.Response[v1.PutAutomationResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg.Automation
	if input == nil {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	value := automations.Automation{ID: input.Id, Title: input.Title, Prompt: input.Prompt, Enabled: input.Enabled}
	switch trigger := input.GetTrigger().(type) {
	case *v1.Automation_Cron:
		value.Kind = automations.AutomationCron
		value.Expression = trigger.Cron.GetExpression()
	case *v1.Automation_Inbox:
		value.Kind = automations.AutomationInbox
	case *v1.Automation_Imap:
		value.Kind = automations.AutomationIMAP
		value.IMAPHost = trigger.Imap.GetHost()
		value.IMAPPort = int(trigger.Imap.GetPort())
		value.IMAPUsername = trigger.Imap.GetUsername()
		value.IMAPMailbox = trigger.Imap.GetMailbox()
	default:
		value.Expression = input.Expression
	}
	saved, token, err := s.Agents.Automation.PutWithCredentials(ctx, account.ID, value, req.Msg.ImapPassword)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(&v1.PutAutomationResponse{Automation: asAutomation(saved), InboxToken: token})
	if token != "" {
		result.Header().Set("Cache-Control", "no-store")
	}
	return result, nil
}

func (s AutomationAPI) DeleteAutomation(ctx context.Context, req *connect.Request[v1.DeleteAutomationRequest]) (*connect.Response[v1.DeleteAutomationResponse], error) {
	return endpoint.AccountAction[v1.DeleteAutomationResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Agents.Automation.Delete(ctx, accountID, req.Msg.Id)
	})
}

func (s AutomationAPI) ListAutomationMessages(ctx context.Context, req *connect.Request[v1.ListAutomationMessagesRequest]) (*connect.Response[v1.ListAutomationMessagesResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	values, err := s.Agents.Automation.ListAutomationMessages(ctx, account.ID, req.Msg.AutomationId, req.Msg.Before)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := &v1.ListAutomationMessagesResponse{}
	if len(values) > automations.AutomationMessagePageSize {
		values = values[:automations.AutomationMessagePageSize]
		result.NextBefore = values[len(values)-1].Cursor
	}
	for _, value := range values {
		result.Messages = append(result.Messages, &v1.AutomationMessage{
			Id: value.ID, From: value.From, Subject: value.Subject, Body: value.Body, RawJson: value.RawJSON,
			ReceivedAt: value.ReceivedAt, Delivered: value.Delivered, BodyStatus: value.BodyStatus,
			Topic: value.Topic, ReadByClara: value.ReadByClara,
		})
	}
	return connect.NewResponse(result), nil
}

func (s AutomationAPI) AddAutomationMessage(ctx context.Context, req *connect.Request[v1.AddAutomationMessageRequest]) (*connect.Response[v1.AddAutomationMessageResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.AddAutomationMessageResponse, error) {
		input := req.Msg
		id, err := s.Agents.Automation.AddAutomationMessage(ctx, accountID, input.AutomationId, input.RequestId, input.Subject, input.Topic, input.Body)
		return &v1.AddAutomationMessageResponse{MessageId: id}, err
	})
}

func (s AutomationAPI) DeleteAutomationMessage(ctx context.Context, req *connect.Request[v1.DeleteAutomationMessageRequest]) (*connect.Response[v1.DeleteAutomationMessageResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.DeleteAutomationMessageResponse, error) {
		cancelled, err := s.Agents.Automation.DeleteAutomationMessage(ctx, accountID, req.Msg.AutomationId, req.Msg.MessageId)
		return &v1.DeleteAutomationMessageResponse{DeliveryCancelled: cancelled}, err
	})
}

func (s AutomationAPI) RunAutomationNow(ctx context.Context, req *connect.Request[v1.RunAutomationNowRequest]) (*connect.Response[v1.RunAutomationNowResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.RunAutomationNowResponse, error) {
		id, err := s.Agents.Automation.RunNow(ctx, accountID, req.Msg.AutomationId, req.Msg.RequestId)
		return &v1.RunAutomationNowResponse{Id: id}, err
	})
}

func (s AutomationAPI) GetAutomationInboxToken(ctx context.Context, req *connect.Request[v1.GetAutomationInboxTokenRequest]) (*connect.Response[v1.GetAutomationInboxTokenResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	token, err := s.Agents.Automation.GetAutomationInboxToken(ctx, account.ID, req.Msg.AutomationId)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(&v1.GetAutomationInboxTokenResponse{Token: token})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s AutomationAPI) RotateAutomationInboxToken(ctx context.Context, req *connect.Request[v1.RotateAutomationInboxTokenRequest]) (*connect.Response[v1.RotateAutomationInboxTokenResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	token, err := s.Agents.Automation.RotateAutomationInboxToken(ctx, account.ID, req.Msg.AutomationId)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(&v1.RotateAutomationInboxTokenResponse{Token: token})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s AutomationAPI) ListAutomationRuns(ctx context.Context, req *connect.Request[v1.ListAutomationRunsRequest]) (*connect.Response[v1.ListAutomationRunsResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	runs, next, err := s.Agents.Automation.Runs(ctx, account.ID, req.Msg.AutomationId, req.Msg.Before)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	out := &v1.ListAutomationRunsResponse{NextBefore: next}
	for _, r := range runs {
		out.Runs = append(out.Runs, &v1.AutomationRunSummary{Id: r.ID, State: r.State, ScheduledAt: r.ScheduledAt, FinishedAt: r.FinishedAt})
	}
	return connect.NewResponse(out), nil
}
