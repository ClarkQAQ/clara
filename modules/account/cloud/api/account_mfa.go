package accountapi

import (
	"context"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func (s AccountAPI) BeginAuthenticatorSetup(ctx context.Context, req *connect.Request[v1.BeginAuthenticatorSetupRequest]) (*connect.Response[v1.BeginAuthenticatorSetupResponse], error) {
	setup, err := s.Auth.BeginAuthenticatorSetup(ctx, req.Header().Get("Authorization"))
	return SecurityResponse(&v1.BeginAuthenticatorSetupResponse{
		Id: setup.ID, Secret: setup.Secret, ProvisioningUri: setup.ProvisioningURI, ExpiresAt: setup.ExpiresAt,
	}, s.RPCError(ctx, err))
}

func (s AccountAPI) ConfirmAuthenticatorSetup(ctx context.Context, req *connect.Request[v1.ConfirmAuthenticatorSetupRequest]) (*connect.Response[v1.AuthenticatorRecoveryCodesResponse], error) {
	codes, err := s.Auth.ConfirmAuthenticatorSetup(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Code)
	return SecurityResponse(&v1.AuthenticatorRecoveryCodesResponse{RecoveryCodes: codes}, s.RPCError(ctx, err))
}

func (s AccountAPI) DisableAuthenticator(ctx context.Context, req *connect.Request[v1.DisableAuthenticatorRequest]) (*connect.Response[v1.DisableAuthenticatorResponse], error) {
	err := s.Auth.DisableAuthenticator(ctx, req.Header().Get("Authorization"), req.Msg.Code)
	return SecurityResponse(&v1.DisableAuthenticatorResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) RegenerateAuthenticatorRecoveryCodes(ctx context.Context, req *connect.Request[v1.RegenerateAuthenticatorRecoveryCodesRequest]) (*connect.Response[v1.AuthenticatorRecoveryCodesResponse], error) {
	codes, err := s.Auth.RegenerateAuthenticatorRecoveryCodes(ctx, req.Header().Get("Authorization"), req.Msg.Code)
	return SecurityResponse(&v1.AuthenticatorRecoveryCodesResponse{RecoveryCodes: codes}, s.RPCError(ctx, err))
}

func (s AccountAPI) CompleteMFALogin(ctx context.Context, req *connect.Request[v1.CompleteMFALoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	account, token, err := s.Auth.CompleteMFALogin(ctx, req.Msg.Challenge, req.Msg.Code)
	return SecurityResponse(&v1.LoginResponse{Account: endpoint.AsAccount(account), Token: token}, s.RPCError(ctx, err))
}

func (s AccountAPI) VerifySessionAuthenticator(ctx context.Context, req *connect.Request[v1.VerifySessionAuthenticatorRequest]) (*connect.Response[v1.VerifySessionAuthenticatorResponse], error) {
	err := s.Auth.VerifySessionAuthenticator(ctx, req.Header().Get("Authorization"), req.Msg.Code)
	return SecurityResponse(&v1.VerifySessionAuthenticatorResponse{}, s.RPCError(ctx, err))
}

func loginResponse(account *ent.Account, result auth.SignInResult) *v1.LoginResponse {
	if result.Challenge != "" {
		return &v1.LoginResponse{MfaChallenge: result.Challenge}
	}
	return &v1.LoginResponse{Account: endpoint.AsAccount(account), Token: result.Token}
}
