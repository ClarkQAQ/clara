package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/db/query"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func (s *Server) GetAuthMethods(_ context.Context, _ *connect.Request[v1.GetAuthMethodsRequest]) (*connect.Response[v1.GetAuthMethodsResponse], error) {
	msg := &v1.GetAuthMethodsResponse{Registration: s.Auth.Config.Registration}
	if s.OIDC != nil {
		msg.Oidc = s.OIDC.Names()
		sort.Strings(msg.Oidc)
	}
	return connect.NewResponse(msg), nil
}

func (s *Server) ChangePassword(ctx context.Context, req *connect.Request[v1.ChangePasswordRequest]) (*connect.Response[v1.ChangePasswordResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	actor, err := s.Auth.Actor(ctx, req.Header().Get("Authorization"), account.ID)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	err = s.Auth.ChangePassword(ctx, account, actor, req.Msg.OldPassword, req.Msg.NewPassword, req.Header().Get("Authorization"))
	return response(&v1.ChangePasswordResponse{}, s.rpcError(ctx, err))
}

func (s *Server) ListSessions(ctx context.Context, req *connect.Request[v1.ListSessionsRequest]) (*connect.Response[v1.ListSessionsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	items, err := s.Auth.Sessions(ctx, account.ID)
	msg := &v1.ListSessionsResponse{}
	for _, item := range items {
		msg.Sessions = append(msg.Sessions, &v1.Session{Id: item.ID, ExpiresAt: item.Expires})
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) RevokeSession(ctx context.Context, req *connect.Request[v1.RevokeSessionRequest]) (*connect.Response[v1.RevokeSessionResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	actor, err := s.Auth.Actor(ctx, req.Header().Get("Authorization"), account.ID)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	err = s.Auth.RevokeSession(ctx, actor, req.Msg.Id)
	return response(&v1.RevokeSessionResponse{}, s.rpcError(ctx, err))
}

func (s *Server) GetAPIKey(ctx context.Context, req *connect.Request[v1.GetAPIKeyRequest]) (*connect.Response[v1.GetAPIKeyResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Auth.APIKey(ctx, account.ID)
	return response(&v1.GetAPIKeyResponse{LastFour: value.LastFour, CreatedAt: value.CreatedAt}, s.rpcError(ctx, err))
}

func (s *Server) RotateAPIKey(ctx context.Context, req *connect.Request[v1.RotateAPIKeyRequest]) (*connect.Response[v1.RotateAPIKeyResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	actor, err := s.Auth.Actor(ctx, req.Header().Get("Authorization"), account.ID)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	token, value, err := s.Auth.RotateKey(ctx, actor)
	return response(&v1.RotateAPIKeyResponse{Token: token, LastFour: value.LastFour}, s.rpcError(ctx, err))
}

func (s *Server) admin(ctx context.Context, header interface{ Get(string) string }) (query.Account, error) {
	account, err := s.Auth.Authenticate(ctx, header.Get("Authorization"))
	if err != nil {
		return account, s.rpcError(ctx, err)
	}
	if account.Admin == 0 {
		return account, connect.NewError(connect.CodePermissionDenied, errors.New("需要管理员权限"))
	}
	return account, nil
}

func (s *Server) GetUsage(ctx context.Context, req *connect.Request[v1.GetUsageRequest]) (*connect.Response[v1.GetUsageResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	tokens, bytes, err := s.Agents.Usage(ctx, account.ID)
	msg := &v1.GetUsageResponse{Tokens: tokens, TokenQuota: s.Auth.Config.QuotaTokensPerMonth, StorageBytes: bytes, StorageQuota: s.Auth.Config.QuotaStorageBytes}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) adminActor(ctx context.Context, header interface{ Get(string) string }) (audit.Actor, error) {
	value, err := s.admin(ctx, header)
	if err != nil {
		return audit.Actor{}, err
	}
	actor, err := s.Auth.Actor(ctx, header.Get("Authorization"), value.ID)
	return actor, s.rpcError(ctx, err)
}

type accountCursor struct {
	At int64
	ID string
}

func (s *Server) ListAccounts(ctx context.Context, req *connect.Request[v1.ListAccountsRequest]) (*connect.Response[v1.ListAccountsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	input := req.Msg
	if input.From < 0 || input.Until < 0 || (input.Until != 0 && input.Until <= input.From) {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	var cursor accountCursor
	if input.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(input.Cursor)
		if err != nil || len(raw) > 256 || json.Unmarshal(raw, &cursor) != nil || cursor.ID == "" {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
	}
	var admin, disabled any
	if input.Admin != nil {
		admin = *input.Admin
	}
	if input.Enabled != nil {
		disabled = !*input.Enabled
	}
	limit := int(input.Limit)
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	op, order := "<", "DESC"
	if input.OldestFirst {
		op, order = ">", "ASC"
	}
	term := strings.ToLower(strings.TrimSpace(input.Search))
	rows, err := s.Auth.DB.QueryContext(ctx, `SELECT id,email,admin,disabled,details_live,created_at,display_name FROM accounts
	WHERE (instr(lower(email),?)>0 OR instr(lower(id),?)>0 OR instr(lower(display_name),?)>0)
	AND (? IS NULL OR admin=?) AND (? IS NULL OR disabled=?)
	AND created_at>=? AND (?=0 OR created_at<?)
	AND (?='' OR (created_at,id) `+op+` (?,?)) ORDER BY created_at `+order+`,id `+order+` LIMIT ?`,
		term, term, term, admin, admin, disabled, disabled, input.From, input.Until, input.Until, cursor.ID, cursor.At, cursor.ID, limit+1)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	defer rows.Close()
	msg := &v1.ListAccountsResponse{}
	for rows.Next() {
		if len(msg.Accounts) == limit {
			last := msg.Accounts[limit-1]
			raw, _ := json.Marshal(accountCursor{last.CreatedAt, last.Id})
			msg.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		var value query.Account
		if err := rows.Scan(&value.ID, &value.Email, &value.Admin, &value.Disabled, &value.DetailsLive, &value.CreatedAt, &value.DisplayName); err != nil {
			return nil, s.rpcError(ctx, err)
		}
		msg.Accounts = append(msg.Accounts, asAccount(value))
	}
	return response(msg, s.rpcError(ctx, rows.Err()))
}

func (s *Server) CreateAccount(ctx context.Context, req *connect.Request[v1.CreateAccountRequest]) (*connect.Response[v1.CreateAccountResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Auth.Create(ctx, req.Msg.Email, req.Msg.Password, actor)
	return response(&v1.CreateAccountResponse{Account: asAccount(value)}, s.rpcError(ctx, err))
}

func (s *Server) EditAccount(ctx context.Context, req *connect.Request[v1.EditAccountRequest]) (*connect.Response[v1.EditAccountResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	value, err := s.Auth.Edit(ctx, actor, auth.Edit{ID: m.Id, Email: m.Email, Password: m.Password, DisplayName: m.DisplayName, Admin: m.Admin, Enabled: m.Enabled})
	return response(&v1.EditAccountResponse{Account: asAccount(value)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteAccount(ctx context.Context, req *connect.Request[v1.DeleteAccountRequest]) (*connect.Response[v1.DeleteAccountResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.DeleteAccountResponse{}, s.rpcError(ctx, s.Auth.Delete(ctx, actor, req.Msg.Id)))
}

func (s *Server) IssueLoginLink(ctx context.Context, req *connect.Request[v1.IssueLoginLinkRequest]) (*connect.Response[v1.IssueLoginLinkResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	grant, expires, err := s.Auth.Grant(ctx, req.Header().Get("Authorization"), req.Msg.Id)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.IssueLoginLinkResponse{Grant: grant, ExpiresAt: expires})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s *Server) RedeemLoginLink(ctx context.Context, req *connect.Request[v1.RedeemLoginLinkRequest]) (*connect.Response[v1.RedeemLoginLinkResponse], error) {
	value, token, err := s.Auth.Redeem(ctx, req.Msg.Grant)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.RedeemLoginLinkResponse{Account: asAccount(value), Token: token})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s *Server) GetAdminAccount(ctx context.Context, req *connect.Request[v1.GetAdminAccountRequest]) (*connect.Response[v1.GetAdminAccountResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	value, err := s.Auth.DB.Q.AccountByID(ctx, req.Msg.Id)
	return response(&v1.GetAdminAccountResponse{Account: asAccount(value)}, s.rpcError(ctx, err))
}
