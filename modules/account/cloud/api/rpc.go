package accountapi

import (
	"context"

	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
)

func (s AccountAPI) Register(ctx context.Context, req *connect.Request[v1.RegisterRequest]) (*connect.Response[v1.RegisterResponse], error) {
	account, err := s.Auth.RegisterWithTimezone(ctx, req.Msg.Email, req.Msg.Password, req.Msg.Timezone)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	client := auth.BrowserSessionClient(req.Msg.BrowserId, req.Header().Get("User-Agent"))
	token, err := s.Auth.Issue(ctx, account.ID, client)
	return endpoint.Response(&v1.RegisterResponse{Token: token, Account: endpoint.AsAccount(account)}, s.RPCError(ctx, err))
}

func (s AccountAPI) Login(ctx context.Context, req *connect.Request[v1.LoginRequest]) (*connect.Response[v1.LoginResponse], error) {
	account, err := s.Auth.Login(ctx, req.Msg.Email, req.Msg.Password)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	client := auth.BrowserSessionClient(req.Msg.BrowserId, req.Header().Get("User-Agent"))
	result, err := s.Auth.IssuePasswordSession(ctx, account, client)
	return SecurityResponse(loginResponse(account, result), s.RPCError(ctx, err))
}

func (s AccountAPI) Logout(ctx context.Context, req *connect.Request[v1.LogoutRequest]) (*connect.Response[v1.LogoutResponse], error) {
	return endpoint.Response(&v1.LogoutResponse{}, s.RPCError(ctx, s.Auth.Revoke(ctx, req.Header().Get("Authorization"))))
}

func (s AccountAPI) GetAccount(ctx context.Context, req *connect.Request[v1.GetAccountRequest]) (*connect.Response[v1.GetAccountResponse], error) {
	account, err := s.LiveAccount(ctx, req.Header())
	return endpoint.Response(&v1.GetAccountResponse{Account: endpoint.AsAccount(account)}, err)
}

func (s AccountAPI) GetHomeGreetings(ctx context.Context, req *connect.Request[v1.GetHomeGreetingsRequest]) (*connect.Response[v1.GetHomeGreetingsResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.GetHomeGreetingsResponse, error) {
		greetings, err := s.Blobs.ReadHomeGreetings(ctx, accountID)
		return &v1.GetHomeGreetingsResponse{
			Greetings: greetings, UsesDefaults: blob.UsesDefaultHomeGreetings(greetings),
		}, err
	})
}

func (s AccountAPI) UpdateAccount(ctx context.Context, req *connect.Request[v1.UpdateAccountRequest]) (*connect.Response[v1.UpdateAccountResponse], error) {
	return endpoint.AccountRPC(ctx, s.Context, req.Header(), func(accountID string) (*v1.UpdateAccountResponse, error) {
		updated, err := s.Auth.DB.Account.UpdateOneID(accountID).SetDetailsLive(req.Msg.DetailsLive).Save(ctx)
		return &v1.UpdateAccountResponse{Account: endpoint.AsAccount(updated)}, err
	})
}
