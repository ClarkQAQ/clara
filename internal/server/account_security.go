package server

import (
	"context"
	"net/http"
	"strconv"

	"clara/internal/auth"
	"clara/internal/db/ent/oidcidentity"
	"clara/internal/db/ent/passkey"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func securityResponse[T any](msg *T, err error) (*connect.Response[T], error) {
	result, err := response(msg, err)
	if err != nil {
		return nil, err
	}
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s *Server) requestPasskeys(ctx context.Context) *auth.PasskeyOrigin {
	return s.Passkeys.ForOrigin(requestWebOrigin(ctx))
}

func (s *Server) GetAccountSecurity(ctx context.Context, req *connect.Request[v1.GetAccountSecurityRequest]) (*connect.Response[v1.GetAccountSecurityResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	state, err := s.Auth.SecurityState(ctx, req.Header().Get("Authorization"))
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	rp := s.requestPasskeys(ctx)
	msg := &v1.GetAccountSecurityResponse{
		HasPassword: state.HasPassword, AllowChanges: state.AllowChanges, RecentlyVerified: state.RecentlyVerified,
		PasskeysEnabled: rp != nil, PasskeyOrigin: rp.Origin(), EmailChangeEnabled: s.EmailChanges != nil,
		NostrEnabled: s.Auth.NostrEnabled() && requestWebOrigin(ctx) != "", NostrPubkey: state.NostrPubkey,
		AuthenticatorEnabled: state.AuthenticatorEnabled,
	}
	if rp != nil {
		keys, err := s.Auth.DB.Passkey.Query().Where(passkey.AccountIDEQ(state.AccountID), passkey.RpIDEQ(rp.RPID())).
			Order(passkey.ByCreatedAt(), passkey.ByID()).
			Select(passkey.FieldID, passkey.FieldName, passkey.FieldCreatedAt, passkey.FieldLastUsedAt).All(ctx)
		if err != nil {
			return nil, s.rpcError(ctx, err)
		}
		for _, key := range keys {
			msg.Passkeys = append(msg.Passkeys, &v1.Passkey{
				Id: key.ID, Name: key.Name, CreatedAt: key.CreatedAt, LastUsedAt: key.LastUsedAt,
			})
		}
	}
	names := make(map[string]string)
	for _, provider := range s.OIDC.Providers() {
		msg.OidcProviders = append(msg.OidcProviders, &v1.OIDCProvider{Name: provider.Name, Issuer: provider.Issuer})
		if _, ok := names[provider.Issuer]; !ok {
			names[provider.Issuer] = provider.Name
		}
	}
	identities, err := s.Auth.DB.OIDCIdentity.Query().Where(oidcidentity.AccountIDEQ(state.AccountID)).
		Order(oidcidentity.ByID()).Select(oidcidentity.FieldID, oidcidentity.FieldIssuer).All(ctx)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	for _, identity := range identities {
		provider, available := names[identity.Issuer]
		msg.OidcIdentities = append(msg.OidcIdentities, &v1.OIDCIdentity{
			Id: strconv.FormatInt(identity.ID, 10), Issuer: identity.Issuer, Provider: provider, Available: available,
		})
	}
	return securityResponse(msg, nil)
}

func (s *Server) VerifySecurityPassword(ctx context.Context, req *connect.Request[v1.VerifySecurityPasswordRequest]) (*connect.Response[v1.VerifySecurityPasswordResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	err := s.Auth.VerifySecurityPassword(ctx, req.Header().Get("Authorization"), req.Msg.Password)
	return securityResponse(&v1.VerifySecurityPasswordResponse{}, s.rpcError(ctx, err))
}

func (s *Server) BeginPasskeyRegistration(ctx context.Context, req *connect.Request[v1.BeginPasskeyRegistrationRequest]) (*connect.Response[v1.PasskeyOptions], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	value, err := s.requestPasskeys(ctx).BeginRegistration(ctx, req.Header().Get("Authorization"))
	return securityResponse(&v1.PasskeyOptions{Id: value.ID, OptionsJson: value.OptionsJSON}, s.rpcError(ctx, err))
}

func (s *Server) FinishPasskeyRegistration(ctx context.Context, req *connect.Request[v1.FinishPasskeyRegistrationRequest]) (*connect.Response[v1.FinishPasskeyRegistrationResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	value, err := s.requestPasskeys(ctx).FinishRegistration(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Name, req.Msg.CredentialJson)
	return securityResponse(&v1.FinishPasskeyRegistrationResponse{
		Passkey: &v1.Passkey{Id: value.ID, Name: value.Name, CreatedAt: value.CreatedAt, LastUsedAt: value.LastUsedAt},
	}, s.rpcError(ctx, err))
}

func (s *Server) BeginPasskeyLogin(ctx context.Context, _ *connect.Request[v1.BeginPasskeyLoginRequest]) (*connect.Response[v1.PasskeyOptions], error) {
	value, err := s.requestPasskeys(ctx).BeginLogin(ctx)
	return securityResponse(&v1.PasskeyOptions{Id: value.ID, OptionsJson: value.OptionsJSON}, s.rpcError(ctx, err))
}

func (s *Server) FinishPasskeyLogin(ctx context.Context, req *connect.Request[v1.FinishPasskeyLoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	client := auth.BrowserSessionClient(req.Msg.BrowserId, req.Header().Get("User-Agent"))
	value, result, err := s.requestPasskeys(ctx).FinishLogin(ctx, req.Msg.Id, req.Msg.CredentialJson, client)
	return securityResponse(loginResponse(value, result), s.rpcError(ctx, err))
}

func (s *Server) BeginPasskeyReauth(ctx context.Context, req *connect.Request[v1.BeginPasskeyReauthRequest]) (*connect.Response[v1.PasskeyOptions], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	value, err := s.requestPasskeys(ctx).BeginReauth(ctx, req.Header().Get("Authorization"))
	return securityResponse(&v1.PasskeyOptions{Id: value.ID, OptionsJson: value.OptionsJSON}, s.rpcError(ctx, err))
}

func (s *Server) FinishPasskeyReauth(ctx context.Context, req *connect.Request[v1.FinishPasskeyReauthRequest]) (*connect.Response[v1.FinishPasskeyReauthResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	err := s.requestPasskeys(ctx).FinishReauth(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.CredentialJson)
	return securityResponse(&v1.FinishPasskeyReauthResponse{}, s.rpcError(ctx, err))
}

func (s *Server) RenamePasskey(ctx context.Context, req *connect.Request[v1.RenamePasskeyRequest]) (*connect.Response[v1.RenamePasskeyResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	err := s.requestPasskeys(ctx).Rename(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Name)
	return securityResponse(&v1.RenamePasskeyResponse{}, s.rpcError(ctx, err))
}

func (s *Server) RemovePasskey(ctx context.Context, req *connect.Request[v1.RemovePasskeyRequest]) (*connect.Response[v1.RemovePasskeyResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	err := s.requestPasskeys(ctx).Remove(ctx, req.Header().Get("Authorization"), req.Msg.Id, s.OIDC.Issuers())
	return securityResponse(&v1.RemovePasskeyResponse{}, s.rpcError(ctx, err))
}

func (s *Server) BeginEmailChange(ctx context.Context, req *connect.Request[v1.BeginEmailChangeRequest]) (*connect.Response[v1.BeginEmailChangeResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	value, err := s.EmailChanges.Begin(ctx, req.Header().Get("Authorization"), req.Msg.Email)
	return securityResponse(&v1.BeginEmailChangeResponse{Id: value.ID, ExpiresAt: value.ExpiresAt, RetryAt: value.RetryAt}, s.rpcError(ctx, err))
}

func (s *Server) ConfirmEmailChange(ctx context.Context, req *connect.Request[v1.ConfirmEmailChangeRequest]) (*connect.Response[v1.ConfirmEmailChangeResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	value, err := s.EmailChanges.Confirm(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Code)
	return securityResponse(&v1.ConfirmEmailChangeResponse{Account: asAccount(value)}, s.rpcError(ctx, err))
}

func (s *Server) BeginOIDCLink(ctx context.Context, req *connect.Request[v1.BeginOIDCLinkRequest]) (*connect.Response[v1.OIDCAuthorization], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	url, cookie, err := s.OIDC.BeginLink(ctx, req.Header().Get("Authorization"), req.Msg.Provider, requestWebOrigin(ctx))
	return s.oidcAuthorization(ctx, url, cookie, err)
}

func (s *Server) BeginOIDCReauth(ctx context.Context, req *connect.Request[v1.BeginOIDCReauthRequest]) (*connect.Response[v1.OIDCAuthorization], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	url, cookie, err := s.OIDC.BeginReauth(ctx, req.Header().Get("Authorization"), req.Msg.Provider, requestWebOrigin(ctx))
	return s.oidcAuthorization(ctx, url, cookie, err)
}

func (s *Server) oidcAuthorization(ctx context.Context, url string, cookie *http.Cookie, err error) (*connect.Response[v1.OIDCAuthorization], error) {
	result, err := securityResponse(&v1.OIDCAuthorization{AuthorizationUrl: url}, s.rpcError(ctx, err))
	if err != nil {
		return nil, err
	}
	result.Header().Add("Set-Cookie", cookie.String())
	return result, nil
}

func (s *Server) RemoveOIDCIdentity(ctx context.Context, req *connect.Request[v1.RemoveOIDCIdentityRequest]) (*connect.Response[v1.RemoveOIDCIdentityResponse], error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	err := s.Auth.RemoveOIDCIdentity(ctx, req.Header().Get("Authorization"), req.Msg.Id, s.requestPasskeys(ctx).RPID(), s.OIDC.Issuers())
	return securityResponse(&v1.RemoveOIDCIdentityResponse{}, s.rpcError(ctx, err))
}
