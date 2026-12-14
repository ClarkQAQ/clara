package server

import (
	"context"
	"strings"
	"time"

	"clara/internal/billing"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) GetBillingCatalog(ctx context.Context, req *connect.Request[v1.GetBillingCatalogRequest]) (*connect.Response[v1.GetBillingCatalogResponse], error) {
	if req.Msg.Admin {
		if _, err := s.admin(ctx, req.Header()); err != nil {
			return nil, err
		}
	} else if _, err := s.account(ctx, req.Header()); err != nil {
		return nil, err
	}
	svc := s.billingService()
	settings, err := svc.Catalog(ctx)
	if err != nil {
		return nil, s.billingError(ctx, err)
	}
	catalog := asBillingCatalog(settings, svc.Currency, req.Msg.Admin)
	if !req.Msg.Admin {
		rights := []*v1.BillingRights{catalog.Base}
		for _, t := range catalog.Tiers {
			rights = append(rights, t.Rights)
		}
		if err := s.publicToolRights(ctx, rights...); err != nil {
			return nil, s.rpcError(ctx, err)
		}
	}
	return privateBillingResponse(&v1.GetBillingCatalogResponse{Catalog: catalog}), nil
}

func (s *Server) UpdateBillingCatalog(ctx context.Context, req *connect.Request[v1.UpdateBillingCatalogRequest]) (*connect.Response[v1.UpdateBillingCatalogResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	svc := s.billingService()
	input := req.Msg.Catalog
	if input == nil {
		return nil, s.billingError(ctx, billing.ErrInvalid)
	}
	if input.Currency != "" && input.Currency != svc.Currency {
		return nil, s.billingError(ctx, billing.ErrCurrency)
	}
	catalog, err := parseBillingCatalog(input)
	if err != nil {
		return nil, connectError(connect.CodeInvalidArgument, err)
	}
	result, err := svc.SaveCatalog(ctx, actor, input.Revision, catalog)
	if err != nil {
		return nil, s.billingError(ctx, err)
	}
	if s.Agents != nil && result.Revision != input.Revision {
		s.Agents.NotifyLimitsChanged()
	}
	return privateBillingResponse(&v1.UpdateBillingCatalogResponse{Catalog: asBillingCatalog(result, svc.Currency, true)}), nil
}

func asBillingRights(value billing.Rights) *v1.BillingRights {
	tool := func(r billing.ToolRight) *v1.ToolRight {
		return &v1.ToolRight{ChannelId: r.ChannelID, Inherit: r.Inherit, Enabled: r.ChannelID != ""}
	}
	asr := &v1.ToolRight{}
	if value.ASR != nil {
		asr = tool(*value.ASR)
	}
	return &v1.BillingRights{Search: tool(value.Search), Speech: tool(value.Speech), Document: tool(value.Document), Asr: asr,
		PersonalAgent: value.PersonalAgent, StorageBytes: value.StorageBytes, ModelIds: value.ModelIDs}
}

func billingRights(value *v1.BillingRights) billing.Rights {
	tool := func(r *v1.ToolRight) billing.ToolRight {
		return billing.ToolRight{ChannelID: r.GetChannelId(), Inherit: r.GetInherit()}
	}
	var asr *billing.ToolRight
	if value.GetAsr() != nil {
		asr = new(tool(value.GetAsr()))
	}
	return billing.Rights{Search: tool(value.GetSearch()), Speech: tool(value.GetSpeech()), Document: tool(value.GetDocument()), ASR: asr,
		PersonalAgent: value.GetPersonalAgent(), StorageBytes: value.GetStorageBytes(), ModelIDs: value.GetModelIds()}
}

func asBillingCatalog(settings billing.Settings, currency string, admin bool) *v1.BillingCatalog {
	result := &v1.BillingCatalog{Revision: settings.Revision, Currency: currency, Base: asBillingRights(settings.Base)}
	if admin {
		result.DefaultTierId = settings.DefaultTierID
	}
	for _, t := range settings.Tiers {
		if !admin && (!t.Published || t.Archived) {
			continue
		}
		wire := &v1.SubscriptionTier{Id: t.ID, Name: t.Name, DefaultDuration: subscriptionDuration(t.DefaultDuration),
			Description: t.Description, Featured: t.Featured, Published: t.Published, Archived: t.Archived,
			Unlimited: t.Unlimited, BalanceOnly: t.BalanceOnly, Rights: asBillingRights(settings.TierRights(t))}
		if admin {
			wire.Rights = asBillingRights(t.Rights)
			wire.InheritStorage = t.InheritStorage
		}
		for _, w := range t.Windows {
			window := &v1.SubscriptionQuotaWindow{Name: w.Name, Period: w.Period.String()}
			if admin {
				window.Id, window.Amount = w.ID, w.Amount
			}
			wire.Windows = append(wire.Windows, window)
		}
		for _, o := range t.Offers {
			wire.Offers = append(wire.Offers, &v1.BillingOffer{Id: o.ID, Name: o.Name, Price: o.Price, Duration: subscriptionDuration(o.Duration)})
		}
		result.Tiers = append(result.Tiers, wire)
	}
	for _, t := range settings.Topups {
		result.Topups = append(result.Topups, &v1.BillingTopup{Id: t.ID, Amount: t.Amount, Price: t.Price})
	}
	return result
}

func parseCatalogDuration(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == unlimitedSubscriptionDuration {
		return 0, nil
	}
	return parseRuntimeDuration(raw, "subscription_duration")
}

func parseBillingCatalog(input *v1.BillingCatalog) (billing.Settings, error) {
	settings := billing.Settings{Base: billingRights(input.Base), DefaultTierID: input.DefaultTierId}
	for _, t := range input.Tiers {
		d, err := parseCatalogDuration(t.GetDefaultDuration())
		if err != nil {
			return billing.Settings{}, err
		}
		tier := billing.Tier{ID: t.Id, Name: t.Name, DefaultDuration: d, NoExpiration: d == 0, Unlimited: t.Unlimited,
			Description: t.Description, Featured: t.Featured, Published: t.Published, Archived: t.Archived,
			BalanceOnly: t.BalanceOnly, Rights: billingRights(t.Rights), InheritStorage: t.InheritStorage}
		for _, w := range t.Windows {
			period, err := parseRuntimeDuration(w.GetPeriod(), "quota_reset_period")
			if err != nil {
				return billing.Settings{}, err
			}
			tier.Windows = append(tier.Windows, billing.QuotaWindow{ID: w.Id, Name: w.Name, Amount: w.Amount, Period: period})
		}
		for _, offer := range t.Offers {
			duration, err := parseCatalogDuration(offer.GetDuration())
			if err != nil {
				return billing.Settings{}, err
			}
			tier.Offers = append(tier.Offers, billing.Offer{ID: offer.Id, Name: offer.Name, Duration: duration, NoExpiration: duration == 0, Price: offer.Price})
		}
		settings.Tiers = append(settings.Tiers, tier)
	}
	for _, t := range input.Topups {
		settings.Topups = append(settings.Topups, billing.Topup{ID: t.GetId(), Amount: t.GetAmount(), Price: t.GetPrice()})
	}
	return settings, nil
}

func (s *Server) ListBalanceEntries(ctx context.Context, req *connect.Request[v1.ListBalanceEntriesRequest]) (*connect.Response[v1.ListBalanceEntriesResponse], error) {
	msg := req.Msg
	accountID := msg.AccountId
	if msg.Admin {
		if _, err := s.admin(ctx, req.Header()); err != nil {
			return nil, err
		}
	} else {
		account, err := s.account(ctx, req.Header())
		if err != nil {
			return nil, err
		}
		accountID = account.ID
	}
	entries, cursor, err := s.billingService().BalanceEntries(ctx, billing.BalanceFilter{
		AccountID: accountID, Kind: msg.Kind, From: msg.From, Until: msg.Until, Cursor: msg.Cursor,
	})
	if err != nil {
		return nil, s.billingError(ctx, err)
	}
	result := &v1.ListBalanceEntriesResponse{NextCursor: cursor}
	for _, e := range entries {
		result.Entries = append(result.Entries, &v1.BalanceEntry{AccountId: e.AccountID, Kind: e.Kind, Delta: e.Delta,
			BalanceAfter: e.BalanceAfter, Reference: e.Reference, Currency: e.Currency, ModelAlias: e.ModelAlias, CreatedAt: e.CreatedAt, Quantity: e.Quantity})
	}
	return privateBillingResponse(result), nil
}
