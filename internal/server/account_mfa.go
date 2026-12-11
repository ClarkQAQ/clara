package server

import (
	"context"

	"clara/internal/auth"
	"clara/internal/db/ent"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) BeginAuthenticatorSetup(ctx context.Context, req *connect.Request[v1.BeginAuthenticatorSetupRequest]) (*connect.Response[v1.BeginAuthenticatorSetupResponse], error) {
	setup, err := s.Auth.BeginAuthenticatorSetup(ctx, req.Header().Get("Authorization"))
	return securityResponse(&v1.BeginAuthenticatorSetupResponse{
		Id: setup.ID, Secret: setup.Secret, ProvisioningUri: setup.ProvisioningURI, ExpiresAt: setup.ExpiresAt,
	}, s.rpcError(ctx, err))
}

func (s *Server) ConfirmAuthenticatorSetup(ctx context.Context, req *connect.Request[v1.ConfirmAuthenticatorSetupRequest]) (*connect.Response[v1.AuthenticatorRecoveryCodesResponse], error) {
	codes, err := s.Auth.ConfirmAuthenticatorSetup(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Code)
	return securityResponse(&v1.AuthenticatorRecoveryCodesResponse{RecoveryCodes: codes}, s.rpcError(ctx, err))
}

func (s *Server) DisableAuthenticator(ctx context.Context, req *connect.Request[v1.DisableAuthenticatorRequest]) (*connect.Response[v1.DisableAuthenticatorResponse], error) {
	err := s.Auth.DisableAuthenticator(ctx, req.Header().Get("Authorization"), req.Msg.Code)
	return securityResponse(&v1.DisableAuthenticatorResponse{}, s.rpcError(ctx, err))
}

func (s *Server) RegenerateAuthenticatorRecoveryCodes(ctx context.Context, req *connect.Request[v1.RegenerateAuthenticatorRecoveryCodesRequest]) (*connect.Response[v1.AuthenticatorRecoveryCodesResponse], error) {
	codes, err := s.Auth.RegenerateAuthenticatorRecoveryCodes(ctx, req.Header().Get("Authorization"), req.Msg.Code)
	return securityResponse(&v1.AuthenticatorRecoveryCodesResponse{RecoveryCodes: codes}, s.rpcError(ctx, err))
}

func (s *Server) CompleteMFALogin(ctx context.Context, req *connect.Request[v1.CompleteMFALoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	account, token, err := s.Auth.CompleteMFALogin(ctx, req.Msg.Challenge, req.Msg.Code)
	return securityResponse(&v1.LoginResponse{Account: asAccount(account), Token: token}, s.rpcError(ctx, err))
}

func (s *Server) VerifySessionAuthenticator(ctx context.Context, req *connect.Request[v1.VerifySessionAuthenticatorRequest]) (*connect.Response[v1.VerifySessionAuthenticatorResponse], error) {
	err := s.Auth.VerifySessionAuthenticator(ctx, req.Header().Get("Authorization"), req.Msg.Code)
	return securityResponse(&v1.VerifySessionAuthenticatorResponse{}, s.rpcError(ctx, err))
}

func loginResponse(account *ent.Account, result auth.SignInResult) *v1.LoginResponse {
	if result.Challenge != "" {
		return &v1.LoginResponse{MfaChallenge: result.Challenge}
	}
	return &v1.LoginResponse{Account: asAccount(account), Token: result.Token}
}
