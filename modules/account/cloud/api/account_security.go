package accountapi

import (
	"context"
	"net/http"
	"strconv"

	"clara/ent/cloud/oidcidentity"
	"clara/ent/cloud/passkey"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/cloud/cloud/endpoint"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

func SecurityResponse[T any](msg *T, err error) (*connect.Response[T], error) {
	result, err := endpoint.Response(msg, err)
	if err != nil {
		return nil, err
	}
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s AccountAPI) RequestPasskeys(ctx context.Context) *auth.PasskeyOrigin {
	return s.Passkeys.ForOrigin(endpoint.RequestWebOrigin(ctx))
}

func (s AccountAPI) GetAccountSecurity(ctx context.Context, req *connect.Request[v1.GetAccountSecurityRequest]) (*connect.Response[v1.GetAccountSecurityResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	state, err := s.Auth.SecurityState(ctx, req.Header().Get("Authorization"))
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	rp := s.RequestPasskeys(ctx)
	msg := &v1.GetAccountSecurityResponse{
		HasPassword: state.HasPassword, AllowChanges: state.AllowChanges, RecentlyVerified: state.RecentlyVerified,
		PasskeysEnabled: rp != nil, PasskeyOrigin: rp.Origin(), EmailChangeEnabled: s.EmailChanges != nil,
		NostrEnabled: s.Auth.NostrEnabled() && endpoint.RequestWebOrigin(ctx) != "", NostrPubkey: state.NostrPubkey,
		AuthenticatorEnabled: state.AuthenticatorEnabled,
	}
	if rp != nil {
		keys, err := s.Auth.DB.Passkey.Query().Where(passkey.AccountIDEQ(state.AccountID), passkey.RpIDEQ(rp.RPID())).
			Order(passkey.ByCreatedAt(), passkey.ByID()).
			Select(passkey.FieldID, passkey.FieldName, passkey.FieldCreatedAt, passkey.FieldLastUsedAt).All(ctx)
		if err != nil {
			return nil, s.RPCError(ctx, err)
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
		return nil, s.RPCError(ctx, err)
	}
	for _, identity := range identities {
		provider, available := names[identity.Issuer]
		msg.OidcIdentities = append(msg.OidcIdentities, &v1.OIDCIdentity{
			Id: strconv.FormatInt(identity.ID, 10), Issuer: identity.Issuer, Provider: provider, Available: available,
		})
	}
	return SecurityResponse(msg, nil)
}

func (s AccountAPI) VerifySecurityPassword(ctx context.Context, req *connect.Request[v1.VerifySecurityPasswordRequest]) (*connect.Response[v1.VerifySecurityPasswordResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	err := s.Auth.VerifySecurityPassword(ctx, req.Header().Get("Authorization"), req.Msg.Password)
	return SecurityResponse(&v1.VerifySecurityPasswordResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) BeginPasskeyRegistration(ctx context.Context, req *connect.Request[v1.BeginPasskeyRegistrationRequest]) (*connect.Response[v1.PasskeyOptions], error) {
	ctx = store.WithoutDebugLogging(ctx)
	value, err := s.RequestPasskeys(ctx).BeginRegistration(ctx, req.Header().Get("Authorization"))
	return SecurityResponse(&v1.PasskeyOptions{Id: value.ID, OptionsJson: value.OptionsJSON}, s.RPCError(ctx, err))
}

func (s AccountAPI) FinishPasskeyRegistration(ctx context.Context, req *connect.Request[v1.FinishPasskeyRegistrationRequest]) (*connect.Response[v1.FinishPasskeyRegistrationResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	value, err := s.RequestPasskeys(ctx).FinishRegistration(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Name, req.Msg.CredentialJson)
	return SecurityResponse(&v1.FinishPasskeyRegistrationResponse{
		Passkey: &v1.Passkey{Id: value.ID, Name: value.Name, CreatedAt: value.CreatedAt, LastUsedAt: value.LastUsedAt},
	}, s.RPCError(ctx, err))
}

func (s AccountAPI) BeginPasskeyLogin(ctx context.Context, _ *connect.Request[v1.BeginPasskeyLoginRequest]) (*connect.Response[v1.PasskeyOptions], error) {
	value, err := s.RequestPasskeys(ctx).BeginLogin(ctx)
	return SecurityResponse(&v1.PasskeyOptions{Id: value.ID, OptionsJson: value.OptionsJSON}, s.RPCError(ctx, err))
}

func (s AccountAPI) FinishPasskeyLogin(ctx context.Context, req *connect.Request[v1.FinishPasskeyLoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	client := auth.BrowserSessionClient(req.Msg.BrowserId, req.Header().Get("User-Agent"))
	value, result, err := s.RequestPasskeys(ctx).FinishLogin(ctx, req.Msg.Id, req.Msg.CredentialJson, client)
	return SecurityResponse(loginResponse(value, result), s.RPCError(ctx, err))
}

func (s AccountAPI) BeginPasskeyReauth(ctx context.Context, req *connect.Request[v1.BeginPasskeyReauthRequest]) (*connect.Response[v1.PasskeyOptions], error) {
	ctx = store.WithoutDebugLogging(ctx)
	value, err := s.RequestPasskeys(ctx).BeginReauth(ctx, req.Header().Get("Authorization"))
	return SecurityResponse(&v1.PasskeyOptions{Id: value.ID, OptionsJson: value.OptionsJSON}, s.RPCError(ctx, err))
}

func (s AccountAPI) FinishPasskeyReauth(ctx context.Context, req *connect.Request[v1.FinishPasskeyReauthRequest]) (*connect.Response[v1.FinishPasskeyReauthResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	err := s.RequestPasskeys(ctx).FinishReauth(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.CredentialJson)
	return SecurityResponse(&v1.FinishPasskeyReauthResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) RenamePasskey(ctx context.Context, req *connect.Request[v1.RenamePasskeyRequest]) (*connect.Response[v1.RenamePasskeyResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	err := s.RequestPasskeys(ctx).Rename(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Name)
	return SecurityResponse(&v1.RenamePasskeyResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) RemovePasskey(ctx context.Context, req *connect.Request[v1.RemovePasskeyRequest]) (*connect.Response[v1.RemovePasskeyResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	err := s.RequestPasskeys(ctx).Remove(ctx, req.Header().Get("Authorization"), req.Msg.Id, s.OIDC.Issuers())
	return SecurityResponse(&v1.RemovePasskeyResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) BeginEmailChange(ctx context.Context, req *connect.Request[v1.BeginEmailChangeRequest]) (*connect.Response[v1.BeginEmailChangeResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	value, err := s.EmailChanges.Begin(ctx, req.Header().Get("Authorization"), req.Msg.Email)
	return SecurityResponse(&v1.BeginEmailChangeResponse{Id: value.ID, ExpiresAt: value.ExpiresAt, RetryAt: value.RetryAt}, s.RPCError(ctx, err))
}

func (s AccountAPI) ConfirmEmailChange(ctx context.Context, req *connect.Request[v1.ConfirmEmailChangeRequest]) (*connect.Response[v1.ConfirmEmailChangeResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	value, err := s.EmailChanges.Confirm(ctx, req.Header().Get("Authorization"), req.Msg.Id, req.Msg.Code)
	return SecurityResponse(&v1.ConfirmEmailChangeResponse{Account: endpoint.AsAccount(value)}, s.RPCError(ctx, err))
}

func (s AccountAPI) BeginOIDCLink(ctx context.Context, req *connect.Request[v1.BeginOIDCLinkRequest]) (*connect.Response[v1.OIDCAuthorization], error) {
	ctx = store.WithoutDebugLogging(ctx)
	url, cookie, err := s.OIDC.BeginLink(ctx, req.Header().Get("Authorization"), req.Msg.Provider, endpoint.RequestWebOrigin(ctx))
	return s.oidcAuthorization(ctx, url, cookie, err)
}

func (s AccountAPI) BeginOIDCReauth(ctx context.Context, req *connect.Request[v1.BeginOIDCReauthRequest]) (*connect.Response[v1.OIDCAuthorization], error) {
	ctx = store.WithoutDebugLogging(ctx)
	url, cookie, err := s.OIDC.BeginReauth(ctx, req.Header().Get("Authorization"), req.Msg.Provider, endpoint.RequestWebOrigin(ctx))
	return s.oidcAuthorization(ctx, url, cookie, err)
}

func (s AccountAPI) oidcAuthorization(ctx context.Context, url string, cookie *http.Cookie, err error) (*connect.Response[v1.OIDCAuthorization], error) {
	result, err := SecurityResponse(&v1.OIDCAuthorization{AuthorizationUrl: url}, s.RPCError(ctx, err))
	if err != nil {
		return nil, err
	}
	result.Header().Add("Set-Cookie", cookie.String())
	return result, nil
}

func (s AccountAPI) RemoveOIDCIdentity(ctx context.Context, req *connect.Request[v1.RemoveOIDCIdentityRequest]) (*connect.Response[v1.RemoveOIDCIdentityResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	err := s.Auth.RemoveOIDCIdentity(ctx, req.Header().Get("Authorization"), req.Msg.Id, s.RequestPasskeys(ctx).RPID(), s.OIDC.Issuers())
	return SecurityResponse(&v1.RemoveOIDCIdentityResponse{}, s.RPCError(ctx, err))
}
