package channelsapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/secret"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/cloud/cloud/endpoint"
	runtimesettings "clara/internal/selected/settings/cloud"
	"clara/internal/selected/settings/cloud/api"
	"clara/pkg/tool/audio"
	"clara/pkg/tool/audiocpp"
	"clara/pkg/util/httputil"
	"connectrpc.com/connect"
)

type ChannelsAPI struct{ *endpoint.Context }

func (s ChannelsAPI) ToolChannelService() (*toolchannel.Service, error) {
	if s.Agents != nil && s.Agents.ToolChannels != nil {
		return s.Agents.ToolChannels, nil
	}
	box, err := secret.New(s.Auth.Config.SecretsConfigKey)
	if err != nil {
		return nil, err
	}
	return &toolchannel.Service{Wallet: s.BillingService(), Secrets: box, Settings: s.Auth.Settings}, nil
}

func (s ChannelsAPI) toolChannelError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, toolchannel.ErrChanged):
		return endpoint.ConnectError(connect.CodeAborted, err)
	case errors.Is(err, toolchannel.ErrInUse):
		return endpoint.ConnectError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, toolchannel.ErrInvalid), errors.Is(err, runtimesettings.ErrInvalid):
		return endpoint.ConnectError(connect.CodeInvalidArgument, err)
	default:
		return s.RPCError(ctx, err)
	}
}

func (s ChannelsAPI) ListToolChannels(ctx context.Context, req *connect.Request[v1.ListToolChannelsRequest]) (*connect.Response[v1.ListToolChannelsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	svc, err := s.ToolChannelService()
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	channels, err := svc.List(ctx)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	out := &v1.ListToolChannelsResponse{DefaultLimits: s.Auth.Settings.Limits().ToolDefaults().Entries(), BillingCurrency: svc.Wallet.Currency}
	out.Channels = endpoint.AppendMapped(out.Channels, channels, AsToolChannel)
	return connect.NewResponse(out), nil
}

func (s ChannelsAPI) PutToolChannel(ctx context.Context, req *connect.Request[v1.PutToolChannelRequest]) (*connect.Response[v1.PutToolChannelResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	svc, err := s.ToolChannelService()
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	c, err := ParseToolChannel(req.Msg.Channel)
	if err != nil {
		return nil, s.toolChannelError(ctx, err)
	}
	saved, err := svc.Put(ctx, actor, c, channelSecret(req.Msg.Channel))
	if err != nil {
		return nil, s.toolChannelError(ctx, err)
	}
	return connect.NewResponse(&v1.PutToolChannelResponse{Channel: AsToolChannel(saved)}), nil
}

func (s ChannelsAPI) DeleteToolChannel(ctx context.Context, req *connect.Request[v1.DeleteToolChannelRequest]) (*connect.Response[v1.DeleteToolChannelResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	svc, err := s.ToolChannelService()
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	if err := svc.Delete(ctx, actor, req.Msg.Id, req.Msg.Revision); err != nil {
		return nil, s.toolChannelError(ctx, err)
	}
	return connect.NewResponse(&v1.DeleteToolChannelResponse{}), nil
}

func AsToolChannel(c toolchannel.Channel) *v1.ToolChannel {
	out := &v1.ToolChannel{LimitOverrides: c.Limits.Entries(), Id: c.ID, Revision: c.Revision, Name: c.Name, Kind: c.Kind, Provider: c.Provider, Endpoint: c.Endpoint, Model: c.Model, Enabled: c.Enabled,
		HasSecret: c.HasSecret, Price: c.Price, FetchEnabled: c.FetchEnabled, FetchPrice: c.FetchPrice, WsUrl: c.WSURL, FilterMarkdown: c.FilterMarkdown}
	out.McpTransport = c.MCPTransport
	out.McpTools = asMCPTools(c.MCPTools)
	if c.Kind == toolchannel.Speech {
		v := c.Voice
		out.Voice = &v1.RuntimeSpeechSettings{SampleRate: v.SampleRate, Channels: v.Channels, DefaultVoice: v.DefaultVoice, Instruction: v.Instruction, CfgScale: v.CFGScale, Seed: int64(v.Seed), MaxAudioBytes: v.MaxAudioBytes}
		if c.Limits.SpeechTimeout > 0 {
			out.Voice.RequestTimeout = c.Limits.SpeechTimeout.String()
		}
		for _, voice := range v.Voices {
			out.Voice.Voices = append(out.Voice.Voices, &v1.RuntimeSpeechVoice{Alias: voice.Alias, Id: voice.ID, Builtin: voice.Builtin})
		}
	}
	return out
}

func ParseToolChannel(c *v1.ToolChannel) (toolchannel.Channel, error) {
	if c == nil {
		return toolchannel.Channel{}, toolchannel.ErrInvalid
	}
	ch := toolchannel.Channel{ID: c.Id, Revision: c.Revision, Name: c.Name, Kind: c.Kind, Provider: c.Provider, Endpoint: c.Endpoint, Model: c.Model, Enabled: c.Enabled,
		Price: c.Price, FetchEnabled: c.FetchEnabled, FetchPrice: c.FetchPrice, WSURL: c.WsUrl, FilterMarkdown: c.FilterMarkdown}
	if err := ch.Limits.Apply(c.LimitOverrides); err != nil {
		return ch, err
	}
	if ch.Kind == toolchannel.MCP {
		ch.MCPTransport = c.McpTransport
		for _, t := range c.McpTools {
			ch.MCPTools = append(ch.MCPTools, toolchannel.MCPTool{Name: t.GetName(), Description: t.GetDescription(), InputSchema: json.RawMessage(t.GetInputSchemaJson()), OutputSchema: json.RawMessage(t.GetOutputSchemaJson()), ReadOnly: t.GetReadOnly(), Enabled: t.GetEnabled(), Price: t.GetPrice()})
		}
	}
	if ch.Kind == toolchannel.Speech {
		ch.Voice = runtimesettings.DefaultSpeech()
		if v := c.Voice; v != nil {
			if _, set := c.LimitOverrides["speech_timeout"]; !set && v.RequestTimeout != "" {
				timeout, err := settingsapi.ParseRuntimeDuration(v.RequestTimeout, "speech_timeout")
				if err != nil {
					return ch, err
				}
				ch.Limits.SpeechTimeout = toolchannel.LegacySpeechTimeout(timeout)
			}
			if int64(int(v.Seed)) != v.Seed {
				return ch, toolchannel.ErrInvalid
			}
			ch.Voice = runtimesettings.Speech{SampleRate: v.SampleRate, Channels: v.Channels, DefaultVoice: v.DefaultVoice, Instruction: v.Instruction, CFGScale: v.CfgScale, Seed: int(v.Seed), MaxAudioBytes: v.MaxAudioBytes}
			for _, voice := range v.Voices {
				ch.Voice.Voices = append(ch.Voice.Voices, audio.Voice{Alias: voice.GetAlias(), ID: voice.GetId(), Builtin: voice.GetBuiltin()})
			}
		}
	}
	return ch, nil
}

// Account views and the public catalog only expose effective availability.
func (s ChannelsAPI) PublicToolRights(ctx context.Context, rights ...*v1.BillingRights) error {
	var ids []string
	var selected []*v1.ToolRight
	var mcpIDs []string
	var allMCP bool
	for _, r := range rights {
		allMCP = allMCP || r.AllMcpServices
		mcpIDs = append(mcpIDs, r.McpChannelIds...)
		for _, tool := range []*v1.ToolRight{r.Search, r.Speech, r.Document, r.Asr, r.Image} {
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
	channels, err := toolchannel.MCPChannels(ctx, s.Auth.DB.Client, allMCP, mcpIDs)
	if err != nil {
		return err
	}
	for _, r := range rights {
		for _, c := range channels {
			if r.AllMcpServices || slices.Contains(r.McpChannelIds, c.ID) {
				r.McpServiceNames = append(r.McpServiceNames, c.Name)
			}
		}
		r.AllMcpServices = false
		r.McpChannelIds = nil
	}
	for _, tool := range selected {
		tool.Enabled = active[tool.ChannelId]
		tool.ChannelId = ""
	}
	return nil
}

func (s ChannelsAPI) DiscoverAudioModels(ctx context.Context, req *connect.Request[v1.DiscoverAudioModelsRequest]) (*connect.Response[v1.DiscoverAudioModelsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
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
	c := audiocpp.Client{HTTP: httputil.Client(s.Auth.Settings.Limits().HTTPTimeout), Endpoint: req.Msg.Endpoint, Model: req.Msg.Model}
	withVoices := task == "tts" && c.Model != ""
	models, modelErr := c.Models(ctx, withVoices)
	if modelErr != nil && !withVoices {
		return nil, endpoint.PublicConnectError(connect.CodeUnavailable, "audio_discovery_failed", "Could not retrieve audio models")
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
			return nil, endpoint.PublicConnectError(connect.CodeUnavailable, "audio_voices_failed", "Could not retrieve audio voices")
		case err != nil:
			out.Warning = "audio_presets_failed"
		case modelErr != nil:
			out.Warning = "audio_builtin_failed"
		}
	}
	return connect.NewResponse(out), nil
}

func channelSecret(c *v1.ToolChannel) *string {
	if c.Kind != toolchannel.MCP {
		return c.Secret
	}
	if c.McpHeaders == nil {
		return nil
	}
	if len(c.McpHeaders.Values) == 0 {
		return new("")
	}
	raw, _ := json.Marshal(c.McpHeaders.Values)
	return new(string(raw))
}

func asMCPTools(items []toolchannel.MCPTool) []*v1.MCPTool {
	var out []*v1.MCPTool
	for _, t := range items {
		out = append(out, &v1.MCPTool{Name: t.Name, Description: t.Description, InputSchemaJson: string(t.InputSchema), OutputSchemaJson: string(t.OutputSchema), ReadOnly: t.ReadOnly, Enabled: t.Enabled, Price: t.Price})
	}
	return out
}

func (s ChannelsAPI) DiscoverMCPTools(ctx context.Context, req *connect.Request[v1.DiscoverMCPToolsRequest]) (*connect.Response[v1.DiscoverMCPToolsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	c, err := ParseToolChannel(req.Msg.Channel)
	if err != nil || c.Kind != toolchannel.MCP || c.Limits != c.Limits.ForKind(c.Kind) {
		return nil, s.toolChannelError(ctx, toolchannel.ErrInvalid)
	}
	svc, err := s.ToolChannelService()
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.Auth.Settings.Limits().HTTPTimeout)
	defer cancel()
	items, err := svc.DiscoverMCP(ctx, c, channelSecret(req.Msg.Channel), req.Msg.TestOnly)
	if errors.Is(err, toolchannel.ErrChanged) || errors.Is(err, toolchannel.ErrInvalid) {
		return nil, s.toolChannelError(ctx, err)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, endpoint.PublicConnectError(connect.CodeUnavailable, "mcp_discovery_failed", "Could not connect to the MCP service or retrieve its tools")
	}
	return connect.NewResponse(&v1.DiscoverMCPToolsResponse{Tools: asMCPTools(items)}), nil
}
