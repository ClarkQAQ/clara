package chatapi

import (
	"context"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func (s ChatAPI) GetConversationContext(ctx context.Context, req *connect.Request[v1.GetConversationContextRequest]) (*connect.Response[v1.GetConversationContextResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Agents.Inspection == nil {
		return nil, endpoint.PublicConnectError(connect.CodeUnavailable, "agent_unavailable", "Agent is unavailable")
	}
	value, err := s.Agents.Inspection.Inspect(ctx, account.ID, req.Msg)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(value)
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}
