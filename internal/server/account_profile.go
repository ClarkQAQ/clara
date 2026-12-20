package server

import (
	"context"

	"clara/internal/auth"

	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) UpdateAccountName(ctx context.Context, req *connect.Request[v1.UpdateAccountNameRequest]) (*connect.Response[v1.UpdateAccountNameResponse], error) {
	account, err := s.Auth.UpdateAccountName(ctx, req.Header().Get("Authorization"), req.Msg.DisplayName)
	return response(&v1.UpdateAccountNameResponse{Account: asAccount(account)}, s.rpcError(ctx, err))
}

func (s *Server) deletionService() auth.Service {
	authService := s.Auth
	authService.SettlePayments = s.billingService().SettleBeforeDelete
	return authService
}

func (s *Server) DeleteOwnAccount(ctx context.Context, req *connect.Request[v1.DeleteOwnAccountRequest]) (*connect.Response[v1.DeleteOwnAccountResponse], error) {
	err := s.deletionService().DeleteOwnAccount(ctx, req.Header().Get("Authorization"))
	return securityResponse(&v1.DeleteOwnAccountResponse{}, s.rpcError(ctx, err))
}
