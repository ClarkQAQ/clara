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
		rights := make([]*v1.BillingRights, 0, len(catalog.Tiers))
		for _, t := range catalog.Tiers {
			rights = append(rights, t.Rights)
		}
		for _, plan := range catalog.Plans {
			for _, tier := range plan.Tiers {
				rights = append(rights, tier.Rights)
			}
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
		return &v1.ToolRight{ChannelId: r.ChannelID, Enabled: r.ChannelID != ""}
	}
	asr := &v1.ToolRight{}
	if value.ASR != nil {
		asr = tool(*value.ASR)
	}
	return &v1.BillingRights{Search: tool(value.Search), Speech: tool(value.Speech), Document: tool(value.Document), Asr: asr,
		PersonalAgent: value.PersonalAgent, StorageBytes: value.StorageBytes, StorageDisabled: value.StorageDisabled, ModelIds: value.ModelIDs}
}

func billingRights(value *v1.BillingRights) billing.Rights {
	if value == nil {
		return billing.Rights{StorageDisabled: true}
	}
	tool := func(r *v1.ToolRight) billing.ToolRight {
		return billing.ToolRight{ChannelID: r.GetChannelId()}
	}
	var asr *billing.ToolRight
	if value.GetAsr() != nil {
		asr = new(tool(value.GetAsr()))
	}
	return billing.Rights{Search: tool(value.GetSearch()), Speech: tool(value.GetSpeech()), Document: tool(value.GetDocument()), ASR: asr,
		PersonalAgent: value.GetPersonalAgent(), StorageBytes: value.GetStorageBytes(), StorageDisabled: value.GetStorageDisabled(), ModelIDs: value.GetModelIds()}
}

func asBillingCatalog(settings billing.Settings, currency string, admin bool) *v1.BillingCatalog {
	result := &v1.BillingCatalog{Revision: settings.Revision, Currency: currency}
	if admin {
		result.DefaultTierId = settings.DefaultTierID
	}
	plans := make(map[string]*v1.SubscriptionPlan, len(settings.Plans))
	for _, p := range settings.Plans {
		if !admin && (!p.Published || p.Archived) {
			continue
		}
		plan := &v1.SubscriptionPlan{Id: p.ID, Name: p.Name, Headline: p.Headline, Description: p.Description,
			Term: p.Term, Featured: p.Featured, Published: p.Published, Archived: p.Archived}
		for _, note := range p.Notes {
			plan.Notes = append(plan.Notes, &v1.SubscriptionNote{Text: note.Text, LinkText: note.LinkText, Url: note.URL})
		}
		plans[p.ID] = plan
		result.Plans = append(result.Plans, plan)
	}
	for _, t := range settings.Tiers {
		if plan := plans[t.PlanID]; plan != nil {
			plan.Tiers = append(plan.Tiers, asCatalogTier(t, admin))
		} else if t.PlanID == "" && (admin || t.Published && !t.Archived) {
			result.Tiers = append(result.Tiers, asCatalogTier(t, admin))
			result.Plans = append(result.Plans, legacyPlan(t, admin))
		}
	}
	for _, t := range settings.Topups {
		result.Topups = append(result.Topups, &v1.BillingTopup{Id: t.ID, Amount: t.Amount, Price: t.Price})
	}
	return result
}

func asCatalogTier(t billing.Tier, admin bool) *v1.SubscriptionTier {
	wire := &v1.SubscriptionTier{Id: t.ID, Name: t.Name, Label: t.Label, Price: t.Price, DefaultDuration: subscriptionTerm(t.DefaultDuration, t.Monthly),
		Description: t.Description, Featured: t.Featured, Published: t.Published, Archived: t.Archived,
		Unlimited: t.Unlimited, BalanceOnly: t.BalanceOnly, Rights: asBillingRights(t.Rights)}
	for _, benefit := range t.Benefits {
		wire.Benefits = append(wire.Benefits, &v1.SubscriptionBenefit{Icon: benefit.Icon, Text: benefit.Text})
	}
	for _, w := range t.Windows {
		window := &v1.SubscriptionQuotaWindow{Name: w.Name, Period: w.Period.String()}
		if admin {
			window.Id, window.Amount = w.ID, w.Amount
		}
		wire.Windows = append(wire.Windows, window)
	}
	for _, o := range t.Offers {
		wire.Offers = append(wire.Offers, &v1.BillingOffer{Id: o.ID, Name: o.Name, Price: o.Price, Duration: subscriptionTerm(o.Duration, o.Monthly)})
	}
	return wire
}

// A fixed number of hours is never a calendar month.
func legacyPlan(t billing.Tier, admin bool) *v1.SubscriptionPlan {
	offers := t.Offers
	t.Monthly, t.DefaultDuration = !t.NoExpiration, 0
	t.Price, t.Offers = "", nil
	for _, offer := range offers {
		if offer.NoExpiration != t.NoExpiration || offer.Monthly != t.Monthly {
			continue
		}
		if t.Price != "" {
			t.Price, t.Offers = "", nil
			break
		}
		t.Price, t.Offers = offer.Price, []billing.Offer{offer}
	}
	return &v1.SubscriptionPlan{Id: t.ID, Name: t.Name, Description: t.Description, Featured: t.Featured,
		Published: t.Published, Archived: t.Archived, Term: subscriptionTerm(0, t.Monthly), Tiers: []*v1.SubscriptionTier{asCatalogTier(t, admin)}}
}

func parseCatalogDuration(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == unlimitedSubscriptionDuration {
		return 0, nil
	}
	return parseRuntimeDuration(raw, "subscription_duration")
}

func parseBillingCatalog(input *v1.BillingCatalog) (billing.Settings, error) {
	settings := billing.Settings{DefaultTierID: input.DefaultTierId}
	// Legacy clients edit the flat tiers. Plan editors submit only plans.
	if len(input.Tiers) == 0 {
		for _, p := range input.Plans {
			plan := billing.Plan{ID: p.GetId(), Name: p.GetName(), Headline: p.GetHeadline(), Description: p.GetDescription(),
				Term: p.GetTerm(), Featured: p.GetFeatured(), Published: p.GetPublished(), Archived: p.GetArchived()}
			for _, note := range p.GetNotes() {
				plan.Notes = append(plan.Notes, billing.Note{Text: note.GetText(), LinkText: note.GetLinkText(), URL: note.GetUrl()})
			}
			settings.Plans = append(settings.Plans, plan)
			for _, t := range p.GetTiers() {
				tier, err := parseCatalogTier(t)
				if err != nil {
					return billing.Settings{}, err
				}
				tier.PlanID, tier.Label, tier.Price = plan.ID, t.GetLabel(), t.GetPrice()
				for _, item := range t.GetBenefits() {
					tier.Benefits = append(tier.Benefits, billing.Benefit{Icon: item.GetIcon(), Text: item.GetText()})
				}
				settings.Tiers = append(settings.Tiers, tier)
			}
		}
	} else {
		for _, t := range input.Tiers {
			tier, err := parseCatalogTier(t)
			if err != nil {
				return billing.Settings{}, err
			}
			d, err := parseCatalogDuration(t.GetDefaultDuration())
			if err != nil {
				return billing.Settings{}, err
			}
			tier.Name, tier.DefaultDuration, tier.NoExpiration = t.GetName(), d, d == 0
			tier.Description, tier.Featured, tier.Published, tier.Archived = t.Description, t.Featured, t.Published, t.Archived
			for _, offer := range t.Offers {
				duration, err := parseCatalogDuration(offer.GetDuration())
				if err != nil {
					return billing.Settings{}, err
				}
				tier.Offers = append(tier.Offers, billing.Offer{ID: offer.Id, Name: offer.Name, Duration: duration, NoExpiration: duration == 0, Price: offer.Price})
			}
			settings.Tiers = append(settings.Tiers, tier)
		}
	}
	for _, t := range input.Topups {
		settings.Topups = append(settings.Topups, billing.Topup{ID: t.GetId(), Amount: t.GetAmount(), Price: t.GetPrice()})
	}
	return settings, nil
}

func parseCatalogTier(t *v1.SubscriptionTier) (billing.Tier, error) {
	tier := billing.Tier{ID: t.GetId(), Unlimited: t.GetUnlimited(), BalanceOnly: t.GetBalanceOnly(), Rights: billingRights(t.GetRights())}
	for _, w := range t.GetWindows() {
		period, err := parseRuntimeDuration(w.GetPeriod(), "quota_reset_period")
		if err != nil {
			return billing.Tier{}, err
		}
		tier.Windows = append(tier.Windows, billing.QuotaWindow{ID: w.Id, Name: w.Name, Amount: w.Amount, Period: period})
	}
	return tier, nil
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
		result.Entries = append(result.Entries, &v1.BalanceEntry{Id: e.ID(), AccountId: e.AccountID, Kind: e.Kind, Delta: e.Delta,
			BalanceAfter: e.BalanceAfter, Reference: e.Reference, Currency: e.Currency, ModelAlias: e.ModelAlias, CreatedAt: e.CreatedAt, Quantity: e.Quantity})
	}
	return privateBillingResponse(result), nil
}
