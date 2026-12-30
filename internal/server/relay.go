package server

import (
	"context"
	"errors"

	"clara/internal/relay"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/runtimesettings"
	"connectrpc.com/connect"
)

func asModelChannel(c relay.Channel) *v1.ModelChannel {
	out := &v1.ModelChannel{LimitOverrides: c.Limits.Entries(), Id: c.ID, Kind: c.Kind, Name: c.Name, Endpoint: c.Endpoint, Protocols: c.Protocols, Models: c.Models, Enabled: c.Enabled, HasParameters: c.HasParameters}
	if len(c.ModelProtocols) > 0 {
		out.ModelProtocols = &v1.ModelChannelProtocols{Overrides: c.ModelProtocols}
	}
	for _, k := range c.Keys {
		out.Keys = append(out.Keys, &v1.ModelChannelKey{
			Id: k.ID, Name: k.Name, Enabled: k.Enabled, HasSecret: k.HasSecret,
			AccountId: k.AccountID, ExpiresAt: k.ExpiresAt, ReauthRequired: k.ReauthRequired,
		})
	}
	for _, h := range c.Headers {
		out.Headers = append(out.Headers, &v1.ModelChannelHeader{Name: h.Name})
	}
	return out
}

func (s *Server) ListModelChannels(ctx context.Context, req *connect.Request[v1.ListModelChannelsRequest]) (*connect.Response[v1.ListModelChannelsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	values, err := s.Relay.Channels(ctx)
	msg := &v1.ListModelChannelsResponse{DefaultLimits: s.Auth.Settings.Limits().ChannelDefaults().Entries()}
	for _, value := range values {
		msg.Channels = append(msg.Channels, asModelChannel(value))
	}
	return response(msg, s.rpcError(ctx, err))
}

func modelChannelInput(c *v1.ModelChannel) (relay.Channel, error) {
	if c == nil {
		return relay.Channel{}, relay.ErrRoute
	}
	value := relay.Channel{ID: c.Id, Kind: c.Kind, Name: c.Name, Endpoint: c.Endpoint, Protocols: c.Protocols, Models: c.Models, Enabled: c.Enabled, Parameters: c.ParametersJson}
	if c.ModelProtocols != nil {
		value.ModelProtocols = c.ModelProtocols.Overrides
		if value.ModelProtocols == nil {
			value.ModelProtocols = map[string]string{}
		}
	}
	for _, k := range c.Keys {
		value.Keys = append(value.Keys, relay.Key{ID: k.GetId(), Name: k.GetName(), Enabled: k.GetEnabled(), Secret: k.Secret, OAuthDraft: k.GetOauthDraft()})
	}
	for _, h := range c.Headers {
		value.Headers = append(value.Headers, relay.Header{Name: h.GetName(), Value: h.Value})
	}
	err := value.Limits.Apply(c.LimitOverrides)
	return value, err
}

func codexLoginResponse(login relay.CodexLogin, err error) (*connect.Response[v1.CodexLogin], error) {
	return securityResponse(&v1.CodexLogin{
		DraftId: login.DraftID, Status: login.Status, Interval: int32(login.Interval), ExpiresAt: login.ExpiresAt,
		AuthorizationUrl: login.AuthorizationURL, VerificationUrl: login.VerificationURL, UserCode: login.UserCode, AccountId: login.AccountID,
	}, err)
}

func (s *Server) StartCodexLogin(ctx context.Context, req *connect.Request[v1.StartCodexLoginRequest]) (*connect.Response[v1.CodexLogin], error) {
	account, err := s.admin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	var overrides runtimesettings.ChannelLimits
	if err := overrides.Apply(req.Msg.LimitOverrides); err != nil {
		return nil, connectError(connect.CodeInvalidArgument, err)
	}
	login, err := s.Relay.StartCodexLoginWithLimits(ctx, account.ID, req.Msg.Method, overrides)
	return codexLoginResponse(login, s.rpcError(ctx, err))
}

func (s *Server) FinishCodexLogin(ctx context.Context, req *connect.Request[v1.FinishCodexLoginRequest]) (*connect.Response[v1.CodexLogin], error) {
	account, err := s.admin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	login, err := s.Relay.FinishCodexLogin(ctx, account.ID, req.Msg.DraftId, req.Msg.CallbackUrl)
	return codexLoginResponse(login, s.rpcError(ctx, err))
}

func (s *Server) CancelCodexLogin(ctx context.Context, req *connect.Request[v1.CancelCodexLoginRequest]) (*connect.Response[v1.CancelCodexLoginResponse], error) {
	account, err := s.admin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.Relay.CancelCodexLogin(account.ID, req.Msg.DraftId)
	return securityResponse(&v1.CancelCodexLoginResponse{}, s.rpcError(ctx, err))
}

func (s *Server) DiscoverChannelModels(ctx context.Context, req *connect.Request[v1.DiscoverChannelModelsRequest]) (*connect.Response[v1.DiscoverChannelModelsResponse], error) {
	account, err := s.admin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	channel, err := modelChannelInput(req.Msg.Channel)
	if err != nil {
		return nil, connectError(connect.CodeInvalidArgument, err)
	}
	models, err := s.Relay.DiscoverModels(ctx, channel)
	if errors.Is(err, relay.ErrDiscovery) {
		return nil, connectError(connect.CodeUnavailable, err)
	}
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	selected := map[string]bool{}
	for _, value := range req.Msg.Channel.GetModels() {
		selected[value] = true
	}
	result := &v1.DiscoverChannelModelsResponse{DiscoveryId: s.Relay.RememberDiscovery(account.ID, models)}
	limit := relay.RoutingLimit(int(req.Msg.Limit))
	for _, model := range models {
		if selected[model] {
			continue
		}
		result.Total++
		if len(result.Models) < limit {
			result.Models = append(result.Models, model)
		}
	}
	return connect.NewResponse(result), nil
}

func asRoutingOption(value relay.RoutingOption) *v1.RoutingOption {
	return &v1.RoutingOption{Value: value.Value, Label: value.Label, Candidate: int32(value.Candidate),
		KeyId: value.KeyID, ChannelName: value.ChannelName, KeyName: value.KeyName, LabelKind: value.LabelKind}
}

func (s *Server) ListRoutingOptions(ctx context.Context, req *connect.Request[v1.ListRoutingOptionsRequest]) (*connect.Response[v1.ListRoutingOptionsResponse], error) {
	account, err := s.admin(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	input := req.Msg
	values, total, err := s.Relay.RoutingOptions(ctx, account.ID, input.Kind, input.Id, input.Search, int(input.Limit), int(input.Offset), input.Excluded)
	if errors.Is(err, relay.ErrCatalogExpired) {
		return nil, connectError(connect.CodeFailedPrecondition, err)
	}
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := &v1.ListRoutingOptionsResponse{Total: int32(total)}
	for _, value := range values {
		result.Options = append(result.Options, asRoutingOption(value))
	}
	if len(values) > 0 && int(input.Offset)+len(values) < total {
		next := input.Offset + int32(len(values))
		result.NextOffset = &next
	}
	return connect.NewResponse(result), nil
}

func (s *Server) PutModelChannel(ctx context.Context, req *connect.Request[v1.PutModelChannelRequest]) (*connect.Response[v1.PutModelChannelResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := modelChannelInput(req.Msg.Channel)
	if err != nil {
		return nil, connectError(connect.CodeInvalidArgument, err)
	}

	channel, err := s.Relay.PutChannel(ctx, actor, value)
	return response(&v1.PutModelChannelResponse{Channel: asModelChannel(channel)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteModelChannel(ctx context.Context, req *connect.Request[v1.DeleteModelChannelRequest]) (*connect.Response[v1.DeleteModelChannelResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.DeleteModelChannelResponse{}, s.rpcError(ctx, s.Relay.DeleteChannel(ctx, actor, req.Msg.Id)))
}

func reasoningLevels(m relay.Model) []*v1.ReasoningLevel {
	var levels []*v1.ReasoningLevel
	for _, level := range m.Levels() {
		levels = append(levels, &v1.ReasoningLevel{Level: level.Level, DisplayName: level.DisplayName})
	}
	return levels
}

func asModelPrice(price *relay.Price, currency string) *v1.ModelPrice {
	if price == nil {
		return nil
	}
	out := &v1.ModelPrice{Name: price.Name, Currency: currency, Input: price.Input, CacheRead: price.CacheRead, Output: price.Output}
	if schedule := price.WeeklySchedule; schedule != nil {
		out.WeeklySchedule = &v1.WeeklyModelPriceSchedule{Timezone: schedule.Timezone}
		for _, rule := range schedule.Rules {
			outRule := &v1.WeeklyModelPriceRule{
				Name: rule.Name, Weekdays: rule.Weekdays, AllDay: rule.AllDay,
				Input: rule.Input, CacheRead: rule.CacheRead, Output: rule.Output,
			}
			for _, timeRange := range rule.TimedRanges() {
				outRule.TimeRanges = append(outRule.TimeRanges, &v1.WeeklyModelPriceTimeRange{StartTime: timeRange.StartTime, EndTime: timeRange.EndTime})
			}
			if len(outRule.TimeRanges) == 1 {
				outRule.StartTime, outRule.EndTime = outRule.TimeRanges[0].StartTime, outRule.TimeRanges[0].EndTime
			}
			out.WeeklySchedule.Rules = append(out.WeeklySchedule.Rules, outRule)
		}
	}
	return out
}

func modelPriceInput(price *v1.ModelPrice) *relay.Price {
	if price == nil {
		return nil
	}
	out := &relay.Price{Name: price.GetName(), Input: price.Input, CacheRead: price.CacheRead, Output: price.Output}
	if schedule := price.WeeklySchedule; schedule != nil {
		out.WeeklySchedule = &relay.WeeklyPriceSchedule{Timezone: schedule.Timezone}
		for _, rule := range schedule.Rules {
			outRule := relay.WeeklyPriceRule{
				Name: rule.GetName(), Weekdays: rule.GetWeekdays(), AllDay: rule.GetAllDay(), StartTime: rule.GetStartTime(), EndTime: rule.GetEndTime(),
				Input: rule.GetInput(), CacheRead: rule.GetCacheRead(), Output: rule.GetOutput(),
			}
			for _, timeRange := range rule.GetTimeRanges() {
				outRule.TimeRanges = append(outRule.TimeRanges, relay.WeeklyPriceTimeRange{StartTime: timeRange.GetStartTime(), EndTime: timeRange.GetEndTime()})
			}
			out.WeeklySchedule.Rules = append(out.WeeklySchedule.Rules, outRule)
		}
	}
	return out
}

func asManaged(m relay.Model, currency string, channels map[string]relay.Channel) *v1.ManagedModel {
	out := &v1.ManagedModel{LimitOverrides: m.Limits.Entries(), Id: m.ID, DisplayName: m.DisplayName, ApiEnabled: m.APIEnabled, InternalEnabled: m.InternalEnabled, SubscriptionOnly: m.SubscriptionOnly, ContextWindow: m.ContextWindow,
		AllRequestsPrompt: m.AllRequestsPrompt, AgentPrompt: m.AgentPrompt,
		MaxOutputTokens: m.MaxOutput, Modalities: m.Modalities, ReasoningEfforts: m.Efforts, Automatic: m.Automatic, Active: int32(m.Active), ActiveKeyId: m.ActiveKeyID,
		Revision: m.Revision, Price: asModelPrice(m.Price, currency)}
	for _, c := range m.Candidates {
		out.Candidates = append(out.Candidates, &v1.ModelCandidate{ChannelId: c.ChannelID, UpstreamModel: c.Model, KeyId: c.KeyID, ChannelName: channels[c.ChannelID].Name, KeyName: relay.KeyName(channels[c.ChannelID], c.KeyID)})
	}
	if active, ok := relay.ActiveRoutingTarget(m, channels); ok {
		out.ActiveTarget = asRoutingOption(active)
	}
	out.ReasoningLevels = reasoningLevels(m)
	return out
}

func (s *Server) ListManagedModels(ctx context.Context, req *connect.Request[v1.ListManagedModelsRequest]) (*connect.Response[v1.ListManagedModelsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	values, err := s.Relay.Managed(ctx)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	channels, err := s.Relay.RoutingChannels(ctx, values)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	msg := &v1.ListManagedModelsResponse{DefaultLimits: s.Auth.Settings.Limits().ModelDefaults().Entries(), BillingCurrency: s.Relay.Config.BillingCurrency}
	for _, value := range values {
		msg.Models = append(msg.Models, asManaged(value, msg.BillingCurrency, channels))
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) PutManagedModel(ctx context.Context, req *connect.Request[v1.PutManagedModelRequest]) (*connect.Response[v1.PutManagedModelResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg.Model
	if m == nil {
		return nil, s.rpcError(ctx, relay.ErrRoute)
	}
	value := relay.Model{ID: m.Id, DisplayName: m.DisplayName, APIEnabled: m.ApiEnabled, InternalEnabled: m.InternalEnabled, SubscriptionOnly: m.SubscriptionOnly, ContextWindow: m.ContextWindow,
		AllRequestsPrompt: m.AllRequestsPrompt, AgentPrompt: m.AgentPrompt,
		MaxOutput: m.MaxOutputTokens, Modalities: m.Modalities, Efforts: m.ReasoningEfforts, Automatic: m.Automatic, Active: int(m.Active), ActiveKeyID: m.ActiveKeyId,
		Revision: m.Revision, Price: modelPriceInput(m.Price)}
	if err := value.Limits.Apply(m.LimitOverrides); err != nil {
		return nil, connectError(connect.CodeInvalidArgument, err)
	}
	for _, c := range m.Candidates {
		value.Candidates = append(value.Candidates, relay.Candidate{ChannelID: c.GetChannelId(), Model: c.GetUpstreamModel(), KeyID: c.GetKeyId()})
	}
	for _, level := range m.ReasoningLevels {
		value.ReasoningLevels = append(value.ReasoningLevels, relay.ReasoningLevel{Level: level.GetLevel(), DisplayName: level.GetDisplayName()})
	}
	model, err := s.Relay.PutModel(ctx, actor, value)
	return response(&v1.PutManagedModelResponse{Model: asManaged(model, s.Relay.Config.BillingCurrency, nil)}, s.rpcError(ctx, err))
}

func (s *Server) DeleteManagedModel(ctx context.Context, req *connect.Request[v1.DeleteManagedModelRequest]) (*connect.Response[v1.DeleteManagedModelResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	return response(&v1.DeleteManagedModelResponse{}, s.rpcError(ctx, s.Relay.DeleteModel(ctx, actor, req.Msg.Id)))
}

func (s *Server) ListModels(ctx context.Context, req *connect.Request[v1.ListModelsRequest]) (*connect.Response[v1.ListModelsResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.Relay == nil {
		return connect.NewResponse(&v1.ListModelsResponse{}), nil
	}
	options, fallback, err := s.Relay.Models(ctx, account.ID)
	msg := &v1.ListModelsResponse{DefaultAlias: fallback}
	for _, item := range options {
		msg.Models = append(msg.Models, &v1.ModelOption{Alias: item.ID, DisplayName: item.DisplayName, ReasoningEfforts: item.Efforts,
			ContextWindow: item.ContextWindow, MaxOutputTokens: item.MaxOutput, Modalities: item.Modalities, ReasoningLevels: reasoningLevels(item)})
	}
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) RevealModelChannelValue(ctx context.Context, req *connect.Request[v1.RevealModelChannelValueRequest]) (*connect.Response[v1.RevealModelChannelValueResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	value, err := s.Relay.RevealChannelValue(ctx, actor, req.Msg.ChannelId, req.Msg.GetKeyId(), req.Msg.GetHeaderName())
	return securityResponse(&v1.RevealModelChannelValueResponse{Value: value}, s.rpcError(ctx, err))
}

func (s *Server) RevealModelChannelValues(ctx context.Context, req *connect.Request[v1.RevealModelChannelValuesRequest]) (*connect.Response[v1.RevealModelChannelValuesResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	keys, headers, err := s.Relay.RevealChannelValues(ctx, actor, req.Msg.ChannelId)
	return securityResponse(&v1.RevealModelChannelValuesResponse{Keys: keys, Headers: headers}, s.rpcError(ctx, err))
}

func (s *Server) SwitchManagedModelUpstream(ctx context.Context, req *connect.Request[v1.SwitchManagedModelUpstreamRequest]) (*connect.Response[v1.SwitchManagedModelUpstreamResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	model, err := s.Relay.SwitchTarget(ctx, actor, req.Msg.ModelId, int(req.Msg.Candidate), req.Msg.KeyId, req.Msg.Revision)
	return response(&v1.SwitchManagedModelUpstreamResponse{Model: asManaged(model, s.Relay.Config.BillingCurrency, nil)}, s.rpcError(ctx, err))
}
