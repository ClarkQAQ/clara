package accountapi

import (
	"context"

	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func (s AccountAPI) UpdateAccountName(ctx context.Context, req *connect.Request[v1.UpdateAccountNameRequest]) (*connect.Response[v1.UpdateAccountNameResponse], error) {
	account, err := s.Auth.UpdateAccountName(ctx, req.Header().Get("Authorization"), req.Msg.DisplayName)
	return endpoint.Response(&v1.UpdateAccountNameResponse{Account: endpoint.AsAccount(account)}, s.RPCError(ctx, err))
}

func (s AccountAPI) deletionService() auth.Service {
	authService := s.Auth
	authService.SettlePayments = s.BillingService().SettleBeforeDelete
	return authService
}

func (s AccountAPI) DeleteOwnAccount(ctx context.Context, req *connect.Request[v1.DeleteOwnAccountRequest]) (*connect.Response[v1.DeleteOwnAccountResponse], error) {
	err := s.deletionService().DeleteOwnAccount(ctx, req.Header().Get("Authorization"))
	return SecurityResponse(&v1.DeleteOwnAccountResponse{}, s.RPCError(ctx, err))
}
