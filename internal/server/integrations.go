package server

import (
	"context"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/channel"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func asAutomation(value agent.Automation) *v1.Automation {
	return &v1.Automation{Id: value.ID, Title: value.Title, Expression: value.Expression, Prompt: value.Prompt, NextAt: value.Next, Enabled: value.Enabled}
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
	value, err := s.Agents.PutAutomation(ctx, account.ID, agent.Automation{ID: input.Id, Title: input.Title, Expression: input.Expression, Prompt: input.Prompt, Enabled: input.Enabled})
	return response(&v1.PutAutomationResponse{Automation: asAutomation(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteAutomation(ctx context.Context, req *connect.Request[v1.DeleteAutomationRequest]) (*connect.Response[v1.DeleteAutomationResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Agents.DeleteAutomation(ctx, account.ID, req.Msg.Id)
	return response(&v1.DeleteAutomationResponse{}, s.rpcError(ctx, err))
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
