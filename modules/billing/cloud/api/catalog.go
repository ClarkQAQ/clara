package billingapi

import (
	"context"
	"encoding/json"

	v1 "clara/internal/rpc/cloud/v1"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/channels/cloud/api"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/containers/cloud/spec"
	"clara/internal/selected/observability/cloud/api"
	"clara/internal/selected/settings/cloud/api"
	"connectrpc.com/connect"
)

type BillingAPI struct{ *endpoint.Context }

func (s BillingAPI) GetBillingCatalog(ctx context.Context, req *connect.Request[v1.GetBillingCatalogRequest]) (*connect.Response[v1.GetBillingCatalogResponse], error) {
	if req.Msg.Admin {
		if _, err := s.Admin(ctx, req.Header()); err != nil {
			return nil, err
		}
	} else if _, err := s.Account(ctx, req.Header()); err != nil {
		return nil, err
	}
	svc := s.BillingService()
	settings, err := svc.Catalog(ctx)
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	catalog := asBillingCatalog(settings, svc.Currency, req.Msg.Admin)
	if !req.Msg.Admin {
		var rights []*v1.BillingRights
		for _, plan := range catalog.Plans {
			for _, tier := range plan.Tiers {
				rights = append(rights, tier.Rights)
			}
		}
		if err := (channelsapi.ChannelsAPI{Context: s.Context}).PublicToolRights(ctx, rights...); err != nil {
			return nil, s.RPCError(ctx, err)
		}
	}
	return privateBillingResponse(&v1.GetBillingCatalogResponse{Catalog: catalog}), nil
}

func (s BillingAPI) UpdateBillingCatalog(ctx context.Context, req *connect.Request[v1.UpdateBillingCatalogRequest]) (*connect.Response[v1.UpdateBillingCatalogResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	svc := s.BillingService()
	input := req.Msg.Catalog
	if input == nil {
		return nil, s.BillingError(ctx, billing.ErrInvalid)
	}
	if input.Currency != "" && input.Currency != svc.Currency {
		return nil, s.BillingError(ctx, billing.ErrCurrency)
	}
	catalog, err := parseBillingCatalog(input)
	if err != nil {
		return nil, endpoint.ConnectError(connect.CodeInvalidArgument, err)
	}
	result, err := svc.SaveCatalog(ctx, actor, input.Revision, catalog)
	if err != nil {
		return nil, s.BillingError(ctx, err)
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
	return &v1.BillingRights{Search: tool(value.Search), Speech: tool(value.Speech), Document: tool(value.Document), Image: tool(value.Image), Asr: asr,
		PersonalAgent: value.PersonalAgent, StorageBytes: value.StorageBytes, StorageDisabled: value.StorageDisabled, ModelIds: value.ModelIDs, AllMcpServices: value.AllMCPServices, McpChannelIds: value.MCPChannelIDs}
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
	return billing.Rights{Search: tool(value.GetSearch()), Speech: tool(value.GetSpeech()), Document: tool(value.GetDocument()), Image: tool(value.GetImage()), ASR: asr,
		PersonalAgent: value.GetPersonalAgent(), StorageBytes: value.GetStorageBytes(), StorageDisabled: value.GetStorageDisabled(), ModelIDs: value.GetModelIds(), AllMCPServices: value.GetAllMcpServices(), MCPChannelIDs: value.GetMcpChannelIds()}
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
			result.Plans = append(result.Plans, RestoredTierPlan(t, admin))
		}
	}
	for _, t := range settings.Topups {
		result.Topups = append(result.Topups, &v1.BillingTopup{Id: t.ID, Amount: t.Amount, Price: t.Price})
	}
	return result
}

func wireContainerPolicy(p spec.Policy, admin bool) string {
	if p.Count == 0 {
		return ""
	}
	if !admin {
		p = p.Entitlement()
	}
	data, _ := json.Marshal(p)
	return string(data)
}

func asCatalogTier(t billing.Tier, admin bool) *v1.SubscriptionTier {
	wire := &v1.SubscriptionTier{ContainersJson: wireContainerPolicy(t.Containers, admin), Id: t.ID, Name: t.Name, Label: t.Label, Price: t.Price, DefaultDuration: subscriptionTerm(t.DefaultDuration, t.Monthly),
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

// Imported flat catalogs retain their payment terms. A fixed number of hours is never a calendar month.
func RestoredTierPlan(t billing.Tier, admin bool) *v1.SubscriptionPlan {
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

func parseBillingCatalog(input *v1.BillingCatalog) (billing.Settings, error) {
	settings := billing.Settings{DefaultTierID: input.DefaultTierId}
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
	for _, t := range input.Topups {
		settings.Topups = append(settings.Topups, billing.Topup{ID: t.GetId(), Amount: t.GetAmount(), Price: t.GetPrice()})
	}
	return settings, nil
}

func parseCatalogTier(t *v1.SubscriptionTier) (billing.Tier, error) {
	tier := billing.Tier{ID: t.GetId(), Unlimited: t.GetUnlimited(), BalanceOnly: t.GetBalanceOnly(), Rights: billingRights(t.GetRights())}
	if value := t.GetContainersJson(); value != "" && json.Unmarshal([]byte(value), &tier.Containers) != nil {
		return billing.Tier{}, billing.ErrInvalid
	}
	for _, w := range t.GetWindows() {
		period, err := settingsapi.ParseRuntimeDuration(w.GetPeriod(), "quota_reset_period")
		if err != nil {
			return billing.Tier{}, err
		}
		tier.Windows = append(tier.Windows, billing.QuotaWindow{ID: w.Id, Name: w.Name, Amount: w.Amount, Period: period})
	}
	return tier, nil
}

func (s BillingAPI) ListBalanceEntries(ctx context.Context, req *connect.Request[v1.ListBalanceEntriesRequest]) (*connect.Response[v1.ListBalanceEntriesResponse], error) {
	msg := req.Msg
	accountID := msg.AccountId
	if msg.Admin {
		if _, err := s.Admin(ctx, req.Header()); err != nil {
			return nil, err
		}
	} else {
		account, err := s.Account(ctx, req.Header())
		if err != nil {
			return nil, err
		}
		accountID = account.ID
	}
	entries, cursor, err := s.BillingService().BalanceEntries(ctx, billing.BalanceFilter{
		AccountID: accountID, Kind: msg.Kind, From: msg.From, Until: msg.Until, Cursor: msg.Cursor,
	})
	if err != nil {
		return nil, s.BillingError(ctx, err)
	}
	result := &v1.ListBalanceEntriesResponse{NextCursor: cursor}
	for _, e := range entries {
		result.Entries = append(result.Entries, &v1.BalanceEntry{Id: e.ID(), AccountId: e.AccountID, Kind: e.Kind, Delta: e.Delta,
			BalanceAfter: e.BalanceAfter, Reference: e.Reference, Currency: e.Currency, ModelAlias: e.ModelAlias, CreatedAt: e.CreatedAt, Quantity: e.Quantity})
	}
	if msg.Admin {
		labels, err := billingAccountLabels(ctx, s, result.Entries)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		for _, entry := range result.Entries {
			entry.AccountReference = observabilityapi.AccountReference(labels, entry.AccountId, "")
		}
	}
	return privateBillingResponse(result), nil
}
