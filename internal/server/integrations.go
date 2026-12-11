package server

import (
	"context"

	"clara/internal/agent"
	"clara/internal/channel"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func asAutomation(value agent.Automation) *v1.Automation {
	item := &v1.Automation{Id: value.ID, Title: value.Title, Prompt: value.Prompt, Enabled: value.Enabled}
	switch value.Kind {
	case agent.AutomationInbox:
		item.Trigger = &v1.Automation_Inbox{Inbox: &v1.AutomationInboxTrigger{}}
	case agent.AutomationIMAP:
		failure, detail := storedError(value.IMAPError)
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

func (s *Server) ListAutomations(ctx context.Context, req *connect.Request[v1.ListAutomationsRequest]) (*connect.Response[v1.ListAutomationsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	values, err := s.Agents.ListAutomations(ctx, account.ID)
	msg := &v1.ListAutomationsResponse{}
	for _, value := range values {
		msg.Automations = append(msg.Automations, asAutomation(value))
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) PutAutomation(ctx context.Context, req *connect.Request[v1.PutAutomationRequest]) (*connect.Response[v1.PutAutomationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg.Automation
	if input == nil {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	value := agent.Automation{ID: input.Id, Title: input.Title, Prompt: input.Prompt, Enabled: input.Enabled}
	switch trigger := input.GetTrigger().(type) {
	case *v1.Automation_Cron:
		value.Kind = agent.AutomationCron
		value.Expression = trigger.Cron.GetExpression()
	case *v1.Automation_Inbox:
		value.Kind = agent.AutomationInbox
	case *v1.Automation_Imap:
		value.Kind = agent.AutomationIMAP
		value.IMAPHost = trigger.Imap.GetHost()
		value.IMAPPort = int(trigger.Imap.GetPort())
		value.IMAPUsername = trigger.Imap.GetUsername()
		value.IMAPMailbox = trigger.Imap.GetMailbox()
	default:
		value.Expression = input.Expression
	}
	saved, token, err := s.Agents.PutAutomationWithCredentials(ctx, account.ID, value, req.Msg.ImapPassword)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.PutAutomationResponse{Automation: asAutomation(saved), InboxToken: token})
	if token != "" {
		result.Header().Set("Cache-Control", "no-store")
	}
	return result, nil
}

func (s *Server) DeleteAutomation(ctx context.Context, req *connect.Request[v1.DeleteAutomationRequest]) (*connect.Response[v1.DeleteAutomationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.DeleteAutomation(ctx, account.ID, req.Msg.Id)
	return response(&v1.DeleteAutomationResponse{}, s.rpcError(ctx, err))
}

func (s *Server) ListAutomationMessages(ctx context.Context, req *connect.Request[v1.ListAutomationMessagesRequest]) (*connect.Response[v1.ListAutomationMessagesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	values, err := s.Agents.ListAutomationMessages(ctx, account.ID, req.Msg.AutomationId, req.Msg.Before)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := &v1.ListAutomationMessagesResponse{}
	if len(values) > agent.AutomationMessagePageSize {
		values = values[:agent.AutomationMessagePageSize]
		result.NextBefore = values[len(values)-1].Cursor
	}
	for _, value := range values {
		result.Messages = append(result.Messages, &v1.AutomationMessage{
			Id: value.ID, From: value.From, Subject: value.Subject, Body: value.Body, RawJson: value.RawJSON,
			ReceivedAt: value.ReceivedAt, Delivered: value.Delivered, BodyStatus: value.BodyStatus,
			Topic: value.Topic, ReadAt: value.ReadAt, ReadByClara: value.ReadByClara,
		})
	}
	return connect.NewResponse(result), nil
}

func (s *Server) AddAutomationMessage(ctx context.Context, req *connect.Request[v1.AddAutomationMessageRequest]) (*connect.Response[v1.AddAutomationMessageResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg
	id, err := s.Agents.AddAutomationMessage(ctx, account.ID, input.AutomationId, input.RequestId, input.Subject, input.Topic, input.Body)
	return response(&v1.AddAutomationMessageResponse{MessageId: id}, s.rpcError(ctx, err))
}

func (s *Server) MarkAutomationMessageRead(ctx context.Context, req *connect.Request[v1.MarkAutomationMessageReadRequest]) (*connect.Response[v1.MarkAutomationMessageReadResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.CheckAutomationMessageAccess(ctx, account.ID, req.Msg.AutomationId, req.Msg.MessageId)
	return response(&v1.MarkAutomationMessageReadResponse{}, s.rpcError(ctx, err))
}

func (s *Server) DeleteAutomationMessage(ctx context.Context, req *connect.Request[v1.DeleteAutomationMessageRequest]) (*connect.Response[v1.DeleteAutomationMessageResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	cancelled, err := s.Agents.DeleteAutomationMessage(ctx, account.ID, req.Msg.AutomationId, req.Msg.MessageId)
	return response(&v1.DeleteAutomationMessageResponse{DeliveryCancelled: cancelled}, s.rpcError(ctx, err))
}

func (s *Server) RunAutomationNow(ctx context.Context, req *connect.Request[v1.RunAutomationNowRequest]) (*connect.Response[v1.RunAutomationNowResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	id, err := s.Agents.RunAutomationNow(ctx, account.ID, req.Msg.AutomationId, req.Msg.RequestId)
	return response(&v1.RunAutomationNowResponse{Id: id}, s.rpcError(ctx, err))
}

func (s *Server) GetAutomationInboxToken(ctx context.Context, req *connect.Request[v1.GetAutomationInboxTokenRequest]) (*connect.Response[v1.GetAutomationInboxTokenResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	token, err := s.Agents.GetAutomationInboxToken(ctx, account.ID, req.Msg.AutomationId)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.GetAutomationInboxTokenResponse{Token: token})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s *Server) RotateAutomationInboxToken(ctx context.Context, req *connect.Request[v1.RotateAutomationInboxTokenRequest]) (*connect.Response[v1.RotateAutomationInboxTokenResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	token, err := s.Agents.RotateAutomationInboxToken(ctx, account.ID, req.Msg.AutomationId)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.RotateAutomationInboxTokenResponse{Token: token})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func asChannel(value channel.Binding) *v1.Channel {
	return &v1.Channel{Id: value.ID, Platform: value.Platform, Peer: value.Peer, Enabled: value.Enabled}
}

func (s *Server) ListChannels(ctx context.Context, req *connect.Request[v1.ListChannelsRequest]) (*connect.Response[v1.ListChannelsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	values, err := s.Channels.List(ctx, account.ID)
	msg := &v1.ListChannelsResponse{}
	for _, value := range values {
		msg.Channels = append(msg.Channels, asChannel(value))
	}
	for _, bot := range s.Channels.BotPlatforms() {
		msg.Bots = append(msg.Bots, &v1.ChannelBot{Platform: bot.Platform, Username: bot.Username})
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) PutChannel(ctx context.Context, req *connect.Request[v1.PutChannelRequest]) (*connect.Response[v1.PutChannelResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg.Channel
	if input == nil {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	value, err := s.Channels.Put(ctx, account.ID, input.Id, input.Platform, input.Peer, req.Msg.Credential, input.Enabled)
	return response(&v1.PutChannelResponse{Channel: asChannel(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteChannel(ctx context.Context, req *connect.Request[v1.DeleteChannelRequest]) (*connect.Response[v1.DeleteChannelResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Channels.Delete(ctx, account.ID, req.Msg.Id)
	return response(&v1.DeleteChannelResponse{}, s.rpcError(ctx, err))
}

func (s *Server) CreateChannelPairing(ctx context.Context, req *connect.Request[v1.CreateChannelPairingRequest]) (*connect.Response[v1.CreateChannelPairingResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	pairing, err := s.Channels.CreatePairing(ctx, account.ID, req.Msg.Platform)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.CreateChannelPairingResponse{Id: pairing.ID, Code: pairing.Code, ExpiresAt: pairing.ExpiresAt})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s *Server) CheckChannelPairing(ctx context.Context, req *connect.Request[v1.CheckChannelPairingRequest]) (*connect.Response[v1.CheckChannelPairingResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	status, err := s.Channels.CheckPairing(ctx, account.ID, req.Msg.Id)
	return response(&v1.CheckChannelPairingResponse{Status: status}, s.rpcError(ctx, err))
}

func (s *Server) StartWeChat(ctx context.Context, req *connect.Request[v1.StartWeChatRequest]) (*connect.Response[v1.StartWeChatResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	key, url, err := s.Channels.StartWeChat(ctx, account.ID)
	return response(&v1.StartWeChatResponse{Id: key, Url: url}, s.rpcError(ctx, err))
}

func (s *Server) CheckWeChat(ctx context.Context, req *connect.Request[v1.CheckWeChatRequest]) (*connect.Response[v1.CheckWeChatResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	status, err := s.Channels.CheckWeChat(ctx, account.ID, req.Msg.Id, req.Msg.Verification)
	return response(&v1.CheckWeChatResponse{Status: status}, s.rpcError(ctx, err))
}

func (s *Server) ListAutomationRuns(ctx context.Context, req *connect.Request[v1.ListAutomationRunsRequest]) (*connect.Response[v1.ListAutomationRunsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	runs, next, err := s.Agents.ListAutomationRuns(ctx, account.ID, req.Msg.AutomationId, req.Msg.Before)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	out := &v1.ListAutomationRunsResponse{NextBefore: next}
	for _, r := range runs {
		out.Runs = append(out.Runs, &v1.AutomationRunSummary{Id: r.ID, State: r.State, ScheduledAt: r.ScheduledAt, FinishedAt: r.FinishedAt})
	}
	return connect.NewResponse(out), nil
}
