package server

import (
	"context"
	"time"

	automations "clara/internal/agent/automation"
	"clara/internal/agent/host"
	"clara/internal/channel"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func asAutomation(value automations.Automation) *v1.Automation {
	item := &v1.Automation{Id: value.ID, Title: value.Title, Prompt: value.Prompt, Enabled: value.Enabled}
	switch value.Kind {
	case automations.AutomationInbox:
		item.Trigger = &v1.Automation_Inbox{Inbox: &v1.AutomationInboxTrigger{}}
	case automations.AutomationIMAP:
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
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.ListAutomationsResponse, error) {
		values, err := s.Agents.Automation.List(ctx, accountID)
		msg := &v1.ListAutomationsResponse{}
		msg.Automations = appendMapped(msg.Automations, values, asAutomation)
		return msg, err
	})
}

func (s *Server) PutAutomation(ctx context.Context, req *connect.Request[v1.PutAutomationRequest]) (*connect.Response[v1.PutAutomationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg.Automation
	if input == nil {
		return nil, s.rpcError(ctx, host.ErrInvalid)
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
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.PutAutomationResponse{Automation: asAutomation(saved), InboxToken: token})
	if token != "" {
		result.Header().Set("Cache-Control", "no-store")
	}
	return result, nil
}

func (s *Server) DeleteAutomation(ctx context.Context, req *connect.Request[v1.DeleteAutomationRequest]) (*connect.Response[v1.DeleteAutomationResponse], error) {
	return accountAction[v1.DeleteAutomationResponse](ctx, s, req.Header(), func(accountID string) error {
		return s.Agents.Automation.Delete(ctx, accountID, req.Msg.Id)
	})
}

func (s *Server) ListAutomationMessages(ctx context.Context, req *connect.Request[v1.ListAutomationMessagesRequest]) (*connect.Response[v1.ListAutomationMessagesResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	values, err := s.Agents.Automation.ListAutomationMessages(ctx, account.ID, req.Msg.AutomationId, req.Msg.Before)
	if err != nil {
		return nil, s.rpcError(ctx, err)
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

func (s *Server) AddAutomationMessage(ctx context.Context, req *connect.Request[v1.AddAutomationMessageRequest]) (*connect.Response[v1.AddAutomationMessageResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.AddAutomationMessageResponse, error) {
		input := req.Msg
		id, err := s.Agents.Automation.AddAutomationMessage(ctx, accountID, input.AutomationId, input.RequestId, input.Subject, input.Topic, input.Body)
		return &v1.AddAutomationMessageResponse{MessageId: id}, err
	})
}

func (s *Server) DeleteAutomationMessage(ctx context.Context, req *connect.Request[v1.DeleteAutomationMessageRequest]) (*connect.Response[v1.DeleteAutomationMessageResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.DeleteAutomationMessageResponse, error) {
		cancelled, err := s.Agents.Automation.DeleteAutomationMessage(ctx, accountID, req.Msg.AutomationId, req.Msg.MessageId)
		return &v1.DeleteAutomationMessageResponse{DeliveryCancelled: cancelled}, err
	})
}

func (s *Server) RunAutomationNow(ctx context.Context, req *connect.Request[v1.RunAutomationNowRequest]) (*connect.Response[v1.RunAutomationNowResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.RunAutomationNowResponse, error) {
		id, err := s.Agents.Automation.RunNow(ctx, accountID, req.Msg.AutomationId, req.Msg.RequestId)
		return &v1.RunAutomationNowResponse{Id: id}, err
	})
}

func (s *Server) GetAutomationInboxToken(ctx context.Context, req *connect.Request[v1.GetAutomationInboxTokenRequest]) (*connect.Response[v1.GetAutomationInboxTokenResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	token, err := s.Agents.Automation.GetAutomationInboxToken(ctx, account.ID, req.Msg.AutomationId)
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
	token, err := s.Agents.Automation.RotateAutomationInboxToken(ctx, account.ID, req.Msg.AutomationId)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.RotateAutomationInboxTokenResponse{Token: token})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func asChannel(value channel.Binding) *v1.Channel {
	return &v1.Channel{Id: value.ID, Platform: value.Platform, Peer: value.Peer, Enabled: value.Enabled, TransferTimeoutNs: new(int64(value.TransferTimeout))}
}

func (s *Server) ListChannels(ctx context.Context, req *connect.Request[v1.ListChannelsRequest]) (*connect.Response[v1.ListChannelsResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.ListChannelsResponse, error) {
		values, err := s.Channels.List(ctx, accountID)
		msg := &v1.ListChannelsResponse{}
		msg.Channels = appendMapped(msg.Channels, values, asChannel)
		for _, bot := range s.Channels.BotPlatforms() {
			msg.Bots = append(msg.Bots, &v1.ChannelBot{Platform: bot.Platform, Username: bot.Username})
		}
		return msg, err
	})
}

func (s *Server) PutChannel(ctx context.Context, req *connect.Request[v1.PutChannelRequest]) (*connect.Response[v1.PutChannelResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg.Channel
	if input == nil || input.GetTransferTimeoutNs() < 0 {
		return nil, s.rpcError(ctx, host.ErrInvalid)
	}
	value, err := s.Channels.Put(ctx, account.ID, input.Id, input.Platform, input.Peer, req.Msg.Credential, input.Enabled, (*time.Duration)(input.TransferTimeoutNs))
	return response(&v1.PutChannelResponse{Channel: asChannel(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteChannel(ctx context.Context, req *connect.Request[v1.DeleteChannelRequest]) (*connect.Response[v1.DeleteChannelResponse], error) {
	return accountAction[v1.DeleteChannelResponse](ctx, s, req.Header(), func(accountID string) error {
		return s.Channels.Delete(ctx, accountID, req.Msg.Id)
	})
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
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.CheckChannelPairingResponse, error) {
		status, err := s.Channels.CheckPairing(ctx, accountID, req.Msg.Id)
		return &v1.CheckChannelPairingResponse{Status: status}, err
	})
}

func (s *Server) StartWeChat(ctx context.Context, req *connect.Request[v1.StartWeChatRequest]) (*connect.Response[v1.StartWeChatResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.StartWeChatResponse, error) {
		key, url, err := s.Channels.StartWeChat(ctx, accountID)
		return &v1.StartWeChatResponse{Id: key, Url: url}, err
	})
}

func (s *Server) CheckWeChat(ctx context.Context, req *connect.Request[v1.CheckWeChatRequest]) (*connect.Response[v1.CheckWeChatResponse], error) {
	return accountRPC(ctx, s, req.Header(), func(accountID string) (*v1.CheckWeChatResponse, error) {
		status, err := s.Channels.CheckWeChat(ctx, accountID, req.Msg.Id, req.Msg.Verification)
		return &v1.CheckWeChatResponse{Status: status}, err
	})
}

func (s *Server) ListAutomationRuns(ctx context.Context, req *connect.Request[v1.ListAutomationRunsRequest]) (*connect.Response[v1.ListAutomationRunsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	runs, next, err := s.Agents.Automation.Runs(ctx, account.ID, req.Msg.AutomationId, req.Msg.Before)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	out := &v1.ListAutomationRunsResponse{NextBefore: next}
	for _, r := range runs {
		out.Runs = append(out.Runs, &v1.AutomationRunSummary{Id: r.ID, State: r.State, ScheduledAt: r.ScheduledAt, FinishedAt: r.FinishedAt})
	}
	return connect.NewResponse(out), nil
}
