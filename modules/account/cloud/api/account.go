package accountapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/billingsubscription"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	audit "clara/internal/selected/audit/cloud"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/billing/cloud/api"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

type AccountAPI struct{ *endpoint.Context }

func (s AccountAPI) GetAuthMethods(ctx context.Context, _ *connect.Request[v1.GetAuthMethodsRequest]) (*connect.Response[v1.GetAuthMethodsResponse], error) {
	rp := s.RequestPasskeys(ctx)
	msg := &v1.GetAuthMethodsResponse{
		Registration: s.Auth.RegistrationEnabled(), Oidc: s.OIDC.Names(),
		PasskeysEnabled: rp != nil, PasskeyOrigin: rp.Origin(),
		NostrEnabled: s.Auth.NostrEnabled() && endpoint.RequestWebOrigin(ctx) != "",
	}
	return SecurityResponse(msg, nil)
}

func (s AccountAPI) ChangePassword(ctx context.Context, req *connect.Request[v1.ChangePasswordRequest]) (*connect.Response[v1.ChangePasswordResponse], error) {
	account, err := s.LiveAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	actor, err := s.Auth.LiveActor(ctx, req.Header().Get("Authorization"), account.ID)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	err = s.Auth.ChangePassword(ctx, account, actor, req.Msg.OldPassword, req.Msg.NewPassword, req.Header().Get("Authorization"))
	return endpoint.Response(&v1.ChangePasswordResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) ListSessions(ctx context.Context, req *connect.Request[v1.ListSessionsRequest]) (*connect.Response[v1.ListSessionsResponse], error) {
	account, err := s.LiveAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	items, devices, err := s.Auth.SessionOverview(ctx, account.ID, req.Header().Get("Authorization"))
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.ListSessionsResponse{}
	for _, item := range items {
		kind := v1.SessionClientType_SESSION_CLIENT_TYPE_UNSPECIFIED
		switch {
		case item.Delegated:
			kind = v1.SessionClientType_SESSION_CLIENT_TYPE_DELEGATED
		case item.Desktop:
			kind = v1.SessionClientType_SESSION_CLIENT_TYPE_DESKTOP
		case item.BrowserClient:
			kind = v1.SessionClientType_SESSION_CLIENT_TYPE_BROWSER
		}
		msg.Sessions = append(msg.Sessions, &v1.Session{
			Id: item.ID, Current: item.Current, ClientType: kind,
			Browser: item.Browser, Platform: item.Platform, DeviceName: item.DeviceName, SignedInAt: item.SignedInAt,
			TrustedDeviceId: item.TrustedDeviceID, CanTrust: item.CanTrust,
		})
	}
	for _, row := range devices {
		kind := v1.SessionClientType_SESSION_CLIENT_TYPE_BROWSER
		if row.Desktop {
			kind = v1.SessionClientType_SESSION_CLIENT_TYPE_DESKTOP
		}
		msg.TrustedDevices = append(msg.TrustedDevices, &v1.TrustedDevice{
			Id: row.ID, ClientType: kind, Browser: row.Browser, Platform: row.Platform, DeviceName: row.DeviceName, TrustedAt: row.TrustedAt,
		})
	}
	return SecurityResponse(msg, nil)
}

func (s AccountAPI) RevokeSession(ctx context.Context, req *connect.Request[v1.RevokeSessionRequest]) (*connect.Response[v1.RevokeSessionResponse], error) {
	owner, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Auth.RevokeSignInSession(ctx, req.Header().Get("Authorization"), req.Msg.Id)
	if err == nil {
		s.Devices.CheckDesktops(ctx, owner.ID)
	}
	return endpoint.Response(&v1.RevokeSessionResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) RevokeAllSessions(ctx context.Context, req *connect.Request[v1.RevokeAllSessionsRequest]) (*connect.Response[v1.RevokeAllSessionsResponse], error) {
	owner, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Auth.RevokeAllSessions(ctx, req.Header().Get("Authorization"))
	if err == nil {
		s.Devices.CheckDesktops(ctx, owner.ID)
	}
	return SecurityResponse(&v1.RevokeAllSessionsResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) TrustCurrentDevice(ctx context.Context, req *connect.Request[v1.TrustCurrentDeviceRequest]) (*connect.Response[v1.TrustCurrentDeviceResponse], error) {
	err := s.Auth.TrustCurrentDevice(ctx, req.Header().Get("Authorization"), req.Msg.Code)
	if errors.Is(err, auth.ErrDeviceTrustUnavailable) {
		return nil, endpoint.ConnectError(connect.CodeFailedPrecondition, err)
	}
	return SecurityResponse(&v1.TrustCurrentDeviceResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) RemoveTrustedDevice(ctx context.Context, req *connect.Request[v1.RemoveTrustedDeviceRequest]) (*connect.Response[v1.RemoveTrustedDeviceResponse], error) {
	err := s.Auth.RemoveTrustedDevice(ctx, req.Header().Get("Authorization"), req.Msg.Id)
	return SecurityResponse(&v1.RemoveTrustedDeviceResponse{}, s.RPCError(ctx, err))
}

func (s AccountAPI) ListSecurityHistory(ctx context.Context, req *connect.Request[v1.ListSecurityHistoryRequest]) (*connect.Response[v1.ListSecurityHistoryResponse], error) {
	owner, err := s.LiveAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	var cursor audit.SecurityCursor
	if value := req.Msg.Cursor; value != "" {
		if len(value) > 128 {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
		data, err := base64.RawURLEncoding.DecodeString(value)
		if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.ID <= 0 || cursor.At <= 0 {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
	}
	limit := int(req.Msg.Limit)
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	rows, err := audit.SecurityHistory(ctx, s.Auth.DB.Client, owner.ID, cursor, limit+1)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.ListSecurityHistoryResponse{}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		data, err := json.Marshal(audit.SecurityCursor{At: last.CreatedAt, ID: last.ID})
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		msg.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	for _, row := range rows {
		kind := v1.SessionClientType_SESSION_CLIENT_TYPE_UNSPECIFIED
		switch {
		case row.ClientType == audit.DesktopClient:
			kind = v1.SessionClientType_SESSION_CLIENT_TYPE_DESKTOP
		case row.ClientType == audit.DelegatedClient || row.Action == "account.login_link.redeem":
			kind = v1.SessionClientType_SESSION_CLIENT_TYPE_DELEGATED
		case row.ClientType == audit.BrowserClient:
			kind = v1.SessionClientType_SESSION_CLIENT_TYPE_BROWSER
		}
		msg.Events = append(msg.Events, &v1.SecurityEvent{
			Id: row.ID, Action: row.Action, OccurredAt: row.CreatedAt, ClientType: kind,
			Browser: row.Browser, Platform: row.Platform, DeviceName: row.DeviceName,
		})
	}
	return SecurityResponse(msg, nil)
}

func (s AccountAPI) GetAPIKey(ctx context.Context, req *connect.Request[v1.GetAPIKeyRequest]) (*connect.Response[v1.GetAPIKeyResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	account, err := s.LiveAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	getKey := s.Auth.APIKey
	if req.Msg.ReadOnly {
		getKey = s.Auth.LookupAPIKey
	}
	value, err := getKey(ctx, account.ID)
	return SecurityResponse(&v1.GetAPIKeyResponse{LastFour: value.LastFour, CreatedAt: value.CreatedAt, Token: value.Token}, s.RPCError(ctx, err))
}

func (s AccountAPI) RotateAPIKey(ctx context.Context, req *connect.Request[v1.RotateAPIKeyRequest]) (*connect.Response[v1.RotateAPIKeyResponse], error) {
	ctx = store.WithoutDebugLogging(ctx)
	account, err := s.LiveAccount(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	actor, err := s.Auth.Actor(ctx, req.Header().Get("Authorization"), account.ID)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	token, value, err := s.Auth.RotateKey(ctx, actor)
	return SecurityResponse(&v1.RotateAPIKeyResponse{Token: token, LastFour: value.LastFour}, s.RPCError(ctx, err))
}

func (s AccountAPI) GetUsage(ctx context.Context, req *connect.Request[v1.GetUsageRequest]) (*connect.Response[v1.GetUsageResponse], error) {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	tokens, bytes, err := s.Agents.Usage.Read(ctx, account.ID)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	rights, err := billing.ResolveRights(ctx, s.Auth.DB.Client, account.ID, time.Now().UnixMilli())
	msg := &v1.GetUsageResponse{Tokens: tokens, StorageBytes: bytes, StorageQuota: rights.StorageBytes, StorageDisabled: rights.StorageDisabled}
	return endpoint.Response(msg, s.RPCError(ctx, err))
}

type accountCursor struct {
	At int64
	ID string
}

func (s AccountAPI) ListAccounts(ctx context.Context, req *connect.Request[v1.ListAccountsRequest]) (*connect.Response[v1.ListAccountsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	input := req.Msg
	if input.From < 0 || input.Until < 0 || (input.Until != 0 && input.Until <= input.From) {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	var cursor accountCursor
	if input.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(input.Cursor)
		if err != nil || len(raw) > 256 || json.Unmarshal(raw, &cursor) != nil || cursor.ID == "" {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
	}
	accounts := s.Auth.DB.Account.Query().Where(account.CreatedAtGTE(input.From))
	if input.Admin != nil {
		accounts.Where(account.AdminEQ(*input.Admin))
	}
	if input.Enabled != nil {
		accounts.Where(account.DisabledEQ(!*input.Enabled))
	}
	if input.Until != 0 {
		accounts.Where(account.CreatedAtLT(input.Until))
	}
	if term := strings.TrimSpace(input.Search); term != "" {
		nostrTerm := term
		if len(term) == 63 && strings.EqualFold(term[:5], "npub1") {
			if prefix, value, err := nip19.Decode(term); err == nil && prefix == "npub" {
				nostrTerm = value.(nostr.PubKey).Hex()
			}
		}
		accounts.Where(account.Or(account.EmailContainsFold(term), account.IDContainsFold(term),
			account.DisplayNameContainsFold(term), account.NostrPubkeyContainsFold(nostrTerm)))
	}
	limit := int(input.Limit)
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	if input.OldestFirst {
		accounts.Order(ent.Asc(account.FieldCreatedAt, account.FieldID))
		if cursor.ID != "" {
			accounts.Where(account.Or(account.CreatedAtGT(cursor.At),
				account.And(account.CreatedAtEQ(cursor.At), account.IDGT(cursor.ID))))
		}
	} else {
		accounts.Order(ent.Desc(account.FieldCreatedAt, account.FieldID))
		if cursor.ID != "" {
			accounts.Where(account.Or(account.CreatedAtLT(cursor.At),
				account.And(account.CreatedAtEQ(cursor.At), account.IDLT(cursor.ID))))
		}
	}
	rows, err := accounts.Limit(limit + 1).All(ctx)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.ListAccountsResponse{}
	if len(rows) > limit {
		last := rows[limit-1]
		raw, _ := json.Marshal(accountCursor{last.CreatedAt, last.ID})
		msg.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
		rows = rows[:limit]
	}
	msg.Accounts = endpoint.AppendMapped(msg.Accounts, rows, endpoint.AsAccount)
	if input.IncludeBilling && len(rows) > 0 {
		svc := s.BillingService()
		catalog, err := svc.Catalog(ctx)
		if err != nil {
			return nil, billingapi.BillingAPI{Context: s.Context}.BillingError(ctx, err)
		}
		var fallback *v1.BillingSubscription
		if tier, ok := catalog.DefaultTier(); ok {
			fallback = &v1.BillingSubscription{Name: tier.Name, TierId: tier.ID, Active: true, Unlimited: tier.Unlimited, BalanceOnly: tier.BalanceOnly}
		}
		ids := make([]string, 0, len(rows))
		msg.Billing = make(map[string]*v1.BillingOverview, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
			msg.Billing[row.ID] = &v1.BillingOverview{Balance: row.BillingBalance, Currency: svc.Currency, DefaultPlan: fallback}
		}
		at := time.Now().UnixMilli()
		subs, err := s.Auth.DB.BillingSubscription.Query().Where(
			billingsubscription.AccountIDIn(ids...), billingsubscription.IsDefaultEQ(false), billingsubscription.StartsAtLTE(at),
			billingsubscription.Or(billingsubscription.EndsAtEQ(0), billingsubscription.EndsAtGT(at)),
		).All(ctx)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		for _, sub := range subs {
			msg.Billing[sub.AccountID].DefaultPlan = nil
			msg.Billing[sub.AccountID].Subscription = &v1.BillingSubscription{
				Name: sub.TierName, TierId: sub.TierID, StartsAt: sub.StartsAt, EndsAt: sub.EndsAt,
				Active: true, Unlimited: sub.Unlimited,
			}
		}
	}
	return connect.NewResponse(msg), nil
}

func (s AccountAPI) CreateAccount(ctx context.Context, req *connect.Request[v1.CreateAccountRequest]) (*connect.Response[v1.CreateAccountResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Auth.Create(ctx, req.Msg.Email, req.Msg.Password, actor)
	return endpoint.Response(&v1.CreateAccountResponse{Account: endpoint.AsAccount(value)}, s.RPCError(ctx, err))
}

func (s AccountAPI) EditAccount(ctx context.Context, req *connect.Request[v1.EditAccountRequest]) (*connect.Response[v1.EditAccountResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	value, err := s.Auth.Edit(ctx, actor, auth.Edit{ID: m.Id, Email: m.Email, Password: m.Password, DisplayName: m.DisplayName, Admin: m.Admin, Enabled: m.Enabled})
	return endpoint.Response(&v1.EditAccountResponse{Account: endpoint.AsAccount(value)}, s.RPCError(ctx, err))
}

func (s AccountAPI) DeleteAccount(ctx context.Context, req *connect.Request[v1.DeleteAccountRequest]) (*connect.Response[v1.DeleteAccountResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return endpoint.Response(&v1.DeleteAccountResponse{}, s.RPCError(ctx, s.deletionService().Delete(ctx, actor, req.Msg.Id)))
}

func (s AccountAPI) IssueLoginLink(ctx context.Context, req *connect.Request[v1.IssueLoginLinkRequest]) (*connect.Response[v1.IssueLoginLinkResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	grant, expires, err := s.Auth.Grant(ctx, req.Header().Get("Authorization"), req.Msg.Id)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(&v1.IssueLoginLinkResponse{Grant: grant, ExpiresAt: expires})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s AccountAPI) RedeemLoginLink(ctx context.Context, req *connect.Request[v1.RedeemLoginLinkRequest]) (*connect.Response[v1.RedeemLoginLinkResponse], error) {
	value, token, err := s.Auth.Redeem(ctx, req.Msg.Grant)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(&v1.RedeemLoginLinkResponse{Account: endpoint.AsAccount(value), Token: token})
	result.Header().Set("Cache-Control", "no-store")
	return result, nil
}

func (s AccountAPI) GetAdminAccount(ctx context.Context, req *connect.Request[v1.GetAdminAccountRequest]) (*connect.Response[v1.GetAdminAccountResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	value, err := s.Auth.DB.Account.Get(ctx, req.Msg.Id)
	return endpoint.Response(&v1.GetAdminAccountResponse{Account: endpoint.AsAccount(value)}, s.RPCError(ctx, err))
}
