package server

import (
	"context"
	"errors"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/runtimesettings"
	"clara/internal/secret"
	"clara/internal/toolchannel"
	"clara/pkg/tool/audiocpp"
	"connectrpc.com/connect"
)

func (s *Server) toolChannelService() (*toolchannel.Service, error) {
	if s.Agents != nil && s.Agents.ToolChannels != nil {
		return s.Agents.ToolChannels, nil
	}
	box, err := secret.New(s.Auth.Config.SecretsConfigKey)
	if err != nil {
		return nil, err
	}
	return &toolchannel.Service{Wallet: s.billingService(), Secrets: box}, nil
}

func (s *Server) toolChannelError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, toolchannel.ErrChanged):
		return connectError(connect.CodeAborted, err)
	case errors.Is(err, toolchannel.ErrInUse):
		return connectError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, toolchannel.ErrInvalid), errors.Is(err, runtimesettings.ErrInvalid):
		return connectError(connect.CodeInvalidArgument, err)
	default:
		return s.rpcError(ctx, err)
	}
}

func (s *Server) ListToolChannels(ctx context.Context, req *connect.Request[v1.ListToolChannelsRequest]) (*connect.Response[v1.ListToolChannelsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	svc, err := s.toolChannelService()
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	channels, err := svc.List(ctx)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	out := &v1.ListToolChannelsResponse{DefaultLimits: runtimesettings.ToolLimits{}.Effective().Entries(), BillingCurrency: svc.Wallet.Currency}
	for _, ch := range channels {
		out.Channels = append(out.Channels, asToolChannel(ch))
	}
	return connect.NewResponse(out), nil
}

func (s *Server) PutToolChannel(ctx context.Context, req *connect.Request[v1.PutToolChannelRequest]) (*connect.Response[v1.PutToolChannelResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	svc, err := s.toolChannelService()
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	c, err := parseToolChannel(req.Msg.Channel)
	if err != nil {
		return nil, s.toolChannelError(ctx, err)
	}
	saved, err := svc.Put(ctx, actor, c, req.Msg.Channel.Secret)
	if err != nil {
		return nil, s.toolChannelError(ctx, err)
	}
	return connect.NewResponse(&v1.PutToolChannelResponse{Channel: asToolChannel(saved)}), nil
}

func (s *Server) DeleteToolChannel(ctx context.Context, req *connect.Request[v1.DeleteToolChannelRequest]) (*connect.Response[v1.DeleteToolChannelResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	svc, err := s.toolChannelService()
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	if err := svc.Delete(ctx, actor, req.Msg.Id, req.Msg.Revision); err != nil {
		return nil, s.toolChannelError(ctx, err)
	}
	return connect.NewResponse(&v1.DeleteToolChannelResponse{}), nil
}

func asToolChannel(c toolchannel.Channel) *v1.ToolChannel {
	out := &v1.ToolChannel{LimitOverrides: c.Limits.Entries(), Id: c.ID, Revision: c.Revision, Name: c.Name, Kind: c.Kind, Provider: c.Provider, Endpoint: c.Endpoint, Model: c.Model, Enabled: c.Enabled,
		HasSecret: c.HasSecret, Price: c.Price, FetchEnabled: c.FetchEnabled, FetchPrice: c.FetchPrice, WsUrl: c.WSURL, FilterMarkdown: c.FilterMarkdown}
	if c.Kind == toolchannel.Speech {
		v := c.Voice
		out.Voice = &v1.RuntimeSpeechSettings{SampleRate: v.SampleRate, Channels: v.Channels, DefaultVoice: v.DefaultVoice, Instruction: v.Instruction, CfgScale: v.CFGScale, Seed: int64(v.Seed), RequestTimeout: v.RequestTimeout.String(), MaxAudioBytes: v.MaxAudioBytes}
		for _, voice := range v.Voices {
			out.Voice.Voices = append(out.Voice.Voices, &v1.RuntimeSpeechVoice{Alias: voice.Alias, Id: voice.ID, Builtin: voice.Builtin})
		}
	}
	return out
}

func parseToolChannel(c *v1.ToolChannel) (toolchannel.Channel, error) {
	if c == nil {
		return toolchannel.Channel{}, toolchannel.ErrInvalid
	}
	ch := toolchannel.Channel{ID: c.Id, Revision: c.Revision, Name: c.Name, Kind: c.Kind, Provider: c.Provider, Endpoint: c.Endpoint, Model: c.Model, Enabled: c.Enabled,
		Price: c.Price, FetchEnabled: c.FetchEnabled, FetchPrice: c.FetchPrice, WSURL: c.WsUrl, FilterMarkdown: c.FilterMarkdown}
	if err := ch.Limits.Apply(c.LimitOverrides); err != nil {
		return ch, err
	}
	if ch.Kind == toolchannel.Speech {
		ch.Voice = runtimesettings.DefaultSpeech()
		if v := c.Voice; v != nil {
			timeout := ch.Voice.RequestTimeout
			if v.RequestTimeout != "" {
				var err error
				timeout, err = parseRuntimeDuration(v.RequestTimeout, "speech_timeout")
				if err != nil {
					return ch, err
				}
			}
			if int64(int(v.Seed)) != v.Seed {
				return ch, toolchannel.ErrInvalid
			}
			ch.Voice = runtimesettings.Speech{SampleRate: v.SampleRate, Channels: v.Channels, DefaultVoice: v.DefaultVoice, Instruction: v.Instruction, CFGScale: v.CfgScale, Seed: int(v.Seed), RequestTimeout: timeout, MaxAudioBytes: v.MaxAudioBytes}
			for _, voice := range v.Voices {
				ch.Voice.Voices = append(ch.Voice.Voices, runtimesettings.Voice{Alias: voice.GetAlias(), ID: voice.GetId(), Builtin: voice.GetBuiltin()})
			}
		}
	}
	return ch, nil
}

// Account views and the public catalog only expose effective availability.
func (s *Server) publicToolRights(ctx context.Context, rights ...*v1.BillingRights) error {
	var ids []string
	var selected []*v1.ToolRight
	for _, r := range rights {
		for _, tool := range []*v1.ToolRight{r.Search, r.Speech, r.Document, r.Asr} {
			if tool.GetChannelId() != "" {
				ids = append(ids, tool.ChannelId)
				selected = append(selected, tool)
			}
		}
	}
	active, err := toolchannel.Enabled(ctx, s.Auth.DB.Client, ids)
	if err != nil {
		return err
	}
	for _, tool := range selected {
		tool.Enabled = active[tool.ChannelId]
		tool.ChannelId = ""
	}
	return nil
}

func (s *Server) DiscoverAudioModels(ctx context.Context, req *connect.Request[v1.DiscoverAudioModelsRequest]) (*connect.Response[v1.DiscoverAudioModelsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	task := req.Msg.Kind
	switch task {
	case toolchannel.Speech:
		task = "tts"
	case toolchannel.ASR:
	default:
		return nil, s.toolChannelError(ctx, toolchannel.ErrInvalid)
	}
	c := audiocpp.Client{Endpoint: req.Msg.Endpoint, Model: req.Msg.Model}
	withVoices := task == "tts" && c.Model != ""
	models, modelErr := c.Models(ctx, withVoices)
	if modelErr != nil && !withVoices {
		return nil, publicConnectError(connect.CodeUnavailable, "audio_discovery_failed", "Could not retrieve audio models")
	}
	out := &v1.DiscoverAudioModelsResponse{}
	for _, model := range models {
		if model.ID == "" || model.Task != task {
			continue
		}
		out.Models = append(out.Models, &v1.AudioModel{Id: model.ID, Streaming: model.Mode == "streaming"})
		if withVoices && model.ID == c.Model {
			out.BuiltinVoices = model.BuiltinVoices()
		}
	}
	if withVoices {
		voices, err := c.Voices(ctx)
		out.Voices = voices
		switch {
		case err != nil && len(out.BuiltinVoices) == 0:
			return nil, publicConnectError(connect.CodeUnavailable, "audio_voices_failed", "Could not retrieve audio voices")
		case err != nil:
			out.Warning = "audio_presets_failed"
		case modelErr != nil:
			out.Warning = "audio_builtin_failed"
		}
	}
	return connect.NewResponse(out), nil
}
