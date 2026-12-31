package channelsapi

import (
	"context"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	channel "clara/internal/selected/channels/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func asChannel(value channel.Binding) *v1.Channel {
	return &v1.Channel{Id: value.ID, Platform: value.Platform, Peer: value.Peer, Enabled: value.Enabled, TransferTimeoutNs: new(int64(value.TransferTimeout))}
}

func (s ChannelsAPI) ListChannels(ctx context.Context, req *connect.Request[v1.ListChannelsRequest]) (*connect.Response[v1.ListChannelsResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.ListChannelsResponse, error) {
		values, err := s.Channels.List(ctx, accountID)
		msg := &v1.ListChannelsResponse{}
		msg.Channels = endpoint.AppendMapped(msg.Channels, values, asChannel)
		for _, bot := range s.Channels.BotPlatforms() {
			msg.Bots = append(msg.Bots, &v1.ChannelBot{Platform: bot.Platform, Username: bot.Username})
		}
		return msg, err
	})
}

func (s ChannelsAPI) PutChannel(ctx context.Context, req *connect.Request[v1.PutChannelRequest]) (*connect.Response[v1.PutChannelResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg.Channel
	if input == nil || input.GetTransferTimeoutNs() < 0 {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	value, err := s.Channels.Put(ctx, account.ID, input.Id, input.Platform, input.Peer, req.Msg.Credential, input.Enabled, (*time.Duration)(input.TransferTimeoutNs))
	return endpoint.Response(&v1.PutChannelResponse{Channel: asChannel(value)}, s.RPCError(ctx, err))
}

func (s ChannelsAPI) DeleteChannel(ctx context.Context, req *connect.Request[v1.DeleteChannelRequest]) (*connect.Response[v1.DeleteChannelResponse], error) {
	return endpoint.AccountAction[v1.DeleteChannelResponse](ctx, s.Context, req.Header(), func(accountID string) error {
		return s.Channels.Delete(ctx, accountID, req.Msg.Id)
	})
}

func (s ChannelsAPI) CreateChannelPairing(ctx context.Context, req *connect.Request[v1.CreateChannelPairingRequest]) (*connect.Response[v1.CreateChannelPairingResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	pairing, err := s.Channels.CreatePairing(ctx, account.ID, req.Msg.Platform)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(&v1.CreateChannelPairingResponse{Id: pairing.ID, Code: pairing.Code, ExpiresAt: pairing.ExpiresAt})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s ChannelsAPI) CheckChannelPairing(ctx context.Context, req *connect.Request[v1.CheckChannelPairingRequest]) (*connect.Response[v1.CheckChannelPairingResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.CheckChannelPairingResponse, error) {
		status, err := s.Channels.CheckPairing(ctx, accountID, req.Msg.Id)
		return &v1.CheckChannelPairingResponse{Status: status}, err
	})
}

func (s ChannelsAPI) StartWeChat(ctx context.Context, req *connect.Request[v1.StartWeChatRequest]) (*connect.Response[v1.StartWeChatResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.StartWeChatResponse, error) {
		key, url, err := s.Channels.StartWeChat(ctx, accountID)
		return &v1.StartWeChatResponse{Id: key, Url: url}, err
	})
}

func (s ChannelsAPI) CheckWeChat(ctx context.Context, req *connect.Request[v1.CheckWeChatRequest]) (*connect.Response[v1.CheckWeChatResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.CheckWeChatResponse, error) {
		status, err := s.Channels.CheckWeChat(ctx, accountID, req.Msg.Id, req.Msg.Verification)
		return &v1.CheckWeChatResponse{Status: status}, err
	})
}
