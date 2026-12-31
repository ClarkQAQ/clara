package billingapi

import (
	"context"
	"time"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/billing/cloud/payment"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/observability/cloud/api"
	"connectrpc.com/connect"
)

func wireCode(c *ent.RedemptionCode) *v1.RedemptionCode {
	result := &v1.RedemptionCode{
		Code: c.Code, TierId: c.TierID, Amount: c.Amount,
		MaxUses: c.MaxUses, PerAccount: c.PerAccount, Used: c.Used,
		ExpiresAt: c.ExpiresAt, CreatedAt: c.CreatedAt, Disabled: c.Disabled,
	}
	if c.TierID != "" {
		result.Duration = subscriptionTerm(time.Duration(c.DurationMs)*time.Millisecond, c.Monthly)
	}
	return result
}

func (s BillingAPI) CreateRedemptionCode(ctx context.Context, req *connect.Request[v1.CreateRedemptionCodeRequest]) (*connect.Response[v1.CreateRedemptionCodeResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	c := req.Msg.Code
	if c == nil {
		return nil, s.BillingError(ctx, billing.ErrCodeInvalid)
	}
	duration, err := subscriptionOverride(c.Duration)
	if err != nil {
		return nil, endpoint.ConnectError(connect.CodeInvalidArgument, err)
	}
	input := billing.Code{
		Code: c.Code, TierID: c.TierId, Amount: c.Amount,
		Duration: duration, Monthly: c.Duration == monthlySubscriptionDuration, Permanent: c.Duration == unlimitedSubscriptionDuration,
		MaxUses: c.MaxUses, PerAccount: c.PerAccount, ExpiresAt: c.ExpiresAt,
	}
	row, err := s.BillingService().CreateCode(ctx, actor, input)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	return privateBillingResponse(&v1.CreateRedemptionCodeResponse{Code: wireCode(row)}), nil
}

func (s BillingAPI) SetRedemptionCodeStatus(ctx context.Context, req *connect.Request[v1.SetRedemptionCodeStatusRequest]) (*connect.Response[v1.SetRedemptionCodeStatusResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	row, err := s.BillingService().SetCodeDisabled(ctx, actor, req.Msg.Code, req.Msg.Disabled)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	return privateBillingResponse(&v1.SetRedemptionCodeStatusResponse{Code: wireCode(row)}), nil
}

func (s BillingAPI) ListRedemptionCodes(ctx context.Context, req *connect.Request[v1.ListRedemptionCodesRequest]) (*connect.Response[v1.ListRedemptionCodesResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	rows, next, err := s.BillingService().ListCodes(ctx, req.Msg.Search, req.Msg.Before)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	result := &v1.ListRedemptionCodesResponse{NextBefore: next}
	result.Codes = endpoint.AppendMapped(result.Codes, rows, wireCode)
	return privateBillingResponse(result), nil
}

func wireOrder(o billing.Order) *v1.BillingOrder {
	result := &v1.BillingOrder{
		Id: o.Number, AccountId: o.AccountID, Kind: o.Kind, State: o.State,
		Currency: o.Currency, Provider: o.Provider, TierId: o.Tier.ID, TierName: o.Tier.Name,
		OfferId: o.Purchase.OfferID, TopupId: o.Purchase.TopupID,
		Price: o.Price, Amount: o.Amount, Credit: o.Credit, Due: o.Due, Refund: o.Refund,
		RefundState: o.RefundState, Code: o.Purchase.Code, CreatedAt: o.CreatedAt,
		ExpiresAt: o.ExpiresAt, Automatic: o.Automatic, Operation: o.Operation,
		StartsAt: o.StartsAt, EndsAt: o.EndsAt, Sandbox: o.Sandbox, PaidAt: o.PaidAt, CancelRequested: o.CancelRequested,
	}
	if o.Tier.ID != "" {
		result.ContainersJson = wireContainerPolicy(o.Tier.Containers, false)
		result.Duration = subscriptionTerm(o.Duration, o.Monthly)
	}
	for _, r := range o.Refunds {
		result.Refunds = append(result.Refunds, &v1.BillingRefund{PaymentId: r.PaymentID, Amount: r.Amount, State: r.State, OriginalAmount: r.OriginalAmount, BalanceAmount: r.BalanceAmount})
	}
	return result
}

func (s BillingAPI) ListBillingOrders(ctx context.Context, req *connect.Request[v1.ListBillingOrdersRequest]) (*connect.Response[v1.ListBillingOrdersResponse], error) {
	input := req.Msg
	accountID := input.AccountId
	if input.Admin {
		if _, err := s.Admin(ctx, req.Header()); err != nil {
			return nil, err
		}
	} else {
		user, err := s.Account(ctx, req.Header())
		if err != nil {
			return nil, err
		}
		accountID = user.ID
	}
	rows, next, err := s.BillingService().ListOrders(ctx, billing.OrderFilter{
		AccountID: accountID, Kind: input.Kind, Code: input.Code,
		State: input.State, Number: input.Id, Before: input.Before,
		ExcludeRedemptions: input.ExcludeRedemptions,
	})
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	result := &v1.ListBillingOrdersResponse{NextBefore: next}
	for _, row := range rows {
		order := wireOrder(row)
		if input.Admin {
			order.PaymentApplicationId = row.ApplicationID
			order.PaymentApplicationName = row.ApplicationName
			order.TransactionId = row.Transaction
		}
		result.Orders = append(result.Orders, order)
	}
	if input.Admin {
		labels, err := billingAccountLabels(ctx, s, result.Orders)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		for _, order := range result.Orders {
			order.AccountReference = observabilityapi.AccountReference(labels, order.AccountId, "")
		}
	}
	return privateBillingResponse(result), nil
}

func purchase(p *v1.BillingPurchase) billing.Purchase {
	return billing.Purchase{
		TierID: p.GetTierId(), OfferID: p.GetOfferId(), Code: p.GetCode(),
		TopupID: p.GetTopupId(), Amount: p.GetAmount(),
	}
}

func (s BillingAPI) PreviewBillingOrder(ctx context.Context, req *connect.Request[v1.PreviewBillingOrderRequest]) (*connect.Response[v1.PreviewBillingOrderResponse], error) {
	user, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	quote, token, err := s.BillingService().Preview(ctx, user.ID, purchase(req.Msg.Purchase))
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	response := &v1.PreviewBillingOrderResponse{Quote: wireOrder(quote), Token: token}
	for _, m := range quote.Methods {
		response.Methods = append(response.Methods, &v1.BillingPaymentMethod{Provider: m.Provider, Sandbox: m.Sandbox, UnavailableReason: m.UnavailableReason})
	}
	return privateBillingResponse(response), nil
}

func (s BillingAPI) CreateBillingOrder(ctx context.Context, req *connect.Request[v1.CreateBillingOrderRequest]) (*connect.Response[v1.CreateBillingOrderResponse], error) {
	user, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	order, err := s.checkoutService(ctx).Place(ctx, user.ID, purchase(m.Purchase), m.Token, m.IdempotencyKey, m.Provider)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	s.orderChanged(order)
	return privateBillingResponse(&v1.CreateBillingOrderResponse{Order: wireOrder(order), RedirectUrl: order.RedirectURL}), nil
}

func (s BillingAPI) ResolveDebugPayment(ctx context.Context, req *connect.Request[v1.ResolveDebugPaymentRequest]) (*connect.Response[v1.ResolveDebugPaymentResponse], error) {
	user, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	order, err := s.BillingService().ResolveDebug(ctx, user.ID, req.Msg.Id, req.Msg.Result)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	s.orderChanged(order)
	return privateBillingResponse(&v1.ResolveDebugPaymentResponse{Order: wireOrder(order)}), nil
}

func (s BillingAPI) orderChanged(o billing.Order) {
	if s.Agents != nil && o.State == payment.Succeeded && o.Tier.ID != "" {
		s.Agents.NotifyLimitsChanged()
	}
}

func (s BillingAPI) wireBillingPreferences(p *ent.BillingPreference) *v1.BillingPreferences {
	value := &v1.BillingPreferences{
		AutoRenew: p.RenewalStatus == "enabled" || p.RenewalStatus == payment.Processing,
		OfferId:   p.OfferID, RenewalPrice: p.RenewalPrice, RenewalStatus: p.RenewalStatus,
		AutoTopup: p.TopupStatus == "enabled" || p.TopupStatus == payment.Processing,
		Threshold: p.Threshold, Target: p.Target, TopupStatus: p.TopupStatus,
	}
	if s.Auth.Config.PaymentDebugEnabled {
		value.Providers = []string{payment.Debug}
		value.DebugResult = p.DebugResult
		value.DebugRefund = p.DebugRefund
	}
	return value
}

func (s BillingAPI) GetBillingPreferences(ctx context.Context, req *connect.Request[v1.GetBillingPreferencesRequest]) (*connect.Response[v1.GetBillingPreferencesResponse], error) {
	user, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	row, err := s.BillingService().Preferences(ctx, user.ID)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	return privateBillingResponse(&v1.GetBillingPreferencesResponse{Preferences: s.wireBillingPreferences(row)}), nil
}

func (s BillingAPI) UpdateBillingPreferences(ctx context.Context, req *connect.Request[v1.UpdateBillingPreferencesRequest]) (*connect.Response[v1.UpdateBillingPreferencesResponse], error) {
	user, err := s.Account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	p := req.Msg.Preferences
	if p == nil {
		return nil, s.BillingError(ctx, billing.ErrInvalid)
	}
	row, err := s.BillingService().Configure(ctx, user.ID, billing.Options{
		Section: req.Msg.Section, AutoRenew: p.AutoRenew, OfferID: p.OfferId,
		AutoTopup: p.AutoTopup, Threshold: p.Threshold, Target: p.Target,
		DebugResult: p.DebugResult, DebugRefund: p.DebugRefund,
	})
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	return privateBillingResponse(&v1.UpdateBillingPreferencesResponse{Preferences: s.wireBillingPreferences(row)}), nil
}
