package coding

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"clara/internal/setting"
	session "clara/internal/store/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const omittedImage = "[Image content omitted because this model does not support image input.]"

type capabilityModel struct {
	model.LanguageModel
	profile setting.Model
}

func (m capabilityModel) Capabilities() setting.Model { return m.profile }
func (m capabilityModel) options(call model.Call) model.Call {
	if !m.profile.Images() {
		call.Prompt = withoutImages(call.Prompt)
	}
	if call.MaxOutputTokens == nil && m.profile.MaxOutputTokens > 0 {
		call.MaxOutputTokens = new(m.profile.MaxOutputTokens)
	}
	if call.ProviderOptions.ParallelToolCalls == nil && m.profile.SupportsParallelToolCalls != nil {
		call.ProviderOptions.ParallelToolCalls = m.profile.SupportsParallelToolCalls
	}
	if call.ProviderOptions.ReasoningSummary == nil && m.profile.DefaultReasoningSummary != "" {
		call.ProviderOptions.ReasoningSummary = new(m.profile.DefaultReasoningSummary)
	}
	if call.ProviderOptions.ReasoningSummary != nil && *call.ProviderOptions.ReasoningSummary == "none" {
		call.ProviderOptions.ReasoningSummary = nil
	}
	if call.ProviderOptions.TextVerbosity == nil && m.profile.DefaultVerbosity != "" {
		call.ProviderOptions.TextVerbosity = new(m.profile.DefaultVerbosity)
	}
	return call
}
func (m capabilityModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	return m.LanguageModel.Generate(ctx, m.options(call))
}
func (m capabilityModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	return m.LanguageModel.Stream(ctx, m.options(call))
}
func profileOf(m model.LanguageModel) setting.Model {
	if m, ok := m.(interface{ Capabilities() setting.Model }); ok {
		return m.Capabilities()
	}
	return setting.Model{}
}
func withoutImages(messages []model.Message) []model.Message {
	out := session.SummaryMessages(messages)
	for i, message := range messages {
		for j, part := range message.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok && strings.HasPrefix(file.MediaType, "image/") {
				out[i].Content[j] = model.TextPart{Text: omittedImage + " [Image: " + file.Filename + "]"}
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok && strings.HasPrefix(media.MediaType, "image/") {
					result.Output = model.ToolResultOutputContentText{Text: omittedImage + " " + media.Text}
					out[i].Content[j] = result
				}
			}
		}
	}
	return out
}
func (c *Conversation) SupportsImages() bool {
	return c.CurrentConfig().Models[c.Store.Meta().Model].Images()
}
func (c *Conversation) imageTool(profile setting.Model, workspace Workspace) model.AgentTool {
	inner := tool.NewImages(workspace.toolFS(), imageOptions(c.Host.Config.Images.Defaults())).View()
	return imageCapability{AgentTool: inner, enabled: profile.Images()}
}

type imageCapability struct {
	model.AgentTool
	enabled bool
}

func (t imageCapability) Run(ctx context.Context, call model.ToolCall) (model.ToolResponse, error) {
	if !t.enabled {
		return model.NewTextErrorResponse("image_view is not available because this model does not support images"), nil
	}
	return t.AgentTool.Run(ctx, call)
}

type configuredTool struct {
	model.AgentTool
	timeout     time.Duration
	parallel    bool
	bashTimeout *int
	allowImages bool
}

func (t configuredTool) Info() model.ToolInfo {
	info := t.AgentTool.Info()
	if t.timeout > 0 {
		info.Timeout = t.timeout
	}
	if !t.parallel {
		info.Parallel = false
	}
	return info
}
func (t configuredTool) Run(ctx context.Context, call model.ToolCall) (model.ToolResponse, error) {
	if t.timeout > 0 && !t.Info().TaskWait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.timeout)
		defer cancel()
	}
	if t.bashTimeout != nil && t.Info().Name == "bash" {
		var args map[string]json.RawMessage
		if json.Unmarshal([]byte(call.Input), &args) == nil && args != nil && args["timeout"] == nil {
			args["timeout"], _ = json.Marshal(*t.bashTimeout)
			data, err := json.Marshal(args)
			if err != nil {
				return model.ToolResponse{}, err
			}
			call.Input = string(data)
		}
	}
	result, err := t.AgentTool.Run(ctx, call)
	if !t.allowImages && t.Info().Name == "read" && result.Type == "image" {
		return model.NewTextErrorResponse("The selected model does not support image input."), nil
	}
	return result, err
}
func (c *Conversation) configureTools(items []model.AgentTool, profile setting.Model) []model.AgentTool {
	out := make([]model.AgentTool, 0, len(items))
	settings := c.Host.Config.Tools
	parallel := profile.SupportsParallelToolCalls == nil || *profile.SupportsParallelToolCalls
	for _, item := range items {
		info := item.Info()
		if info.Name == "image_view" && !profile.Images() {
			continue
		}
		n := settings.DefaultTimeoutSeconds
		if value, ok := settings.Timeouts[info.Name]; ok {
			n = value
		}
		if remote, ok := item.(interface{ MCPServer() string }); ok {
			if server := c.Host.Config.MCP[remote.MCPServer()]; server.ToolTimeoutSec > 0 {
				n = server.ToolTimeoutSec
			}
		}
		out = append(out, configuredTool{AgentTool: item, timeout: time.Duration(n) * time.Second,
			parallel: parallel, bashTimeout: settings.Bash.TimeoutSeconds, allowImages: profile.Images()})
	}
	return out
}
func (c *Conversation) ModeEffort(mode prompt.Mode) string {
	meta := c.Store.Meta()
	if core.UsesHighestEffort(meta.RuntimeMode) {
		return core.HighestEffort(c.CurrentConfig().Models[meta.Model].SupportedReasoningLevels)
	}
	if mode == prompt.Plan {
		return savedPlanEffort(meta)
	}
	return meta.Effort
}

func savedPlanEffort(meta session.Meta) string {
	if meta.PlanEffort != "" || meta.PlanModelDefault {
		return meta.PlanEffort
	}
	return meta.Effort
}

func (c *Conversation) ChangeSelection(ctx context.Context, provider, name, effort string, mode prompt.Mode) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	staged, err := c.CurrentConfig().StageSelection(sessionView(c.Store.Meta()).Selection, provider, name, effort, mode == prompt.Plan)
	if err != nil {
		return err
	}
	return c.setReasoningSelection(ctx, staged, staged.RuntimeMode)
}

// ChangeReasoningSelection commits Agent and Plan settings together.
func (c *Conversation) ChangeReasoningSelection(ctx context.Context, provider, name, agent, plan string, runtime ...string) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	sel := appwire.Selection{Provider: provider, Model: name, Effort: agent, PlanEffort: plan}
	return c.setReasoningSelection(ctx, sel, runtime...)
}

func (c *Conversation) ApplySelection(ctx context.Context, sel appwire.Selection) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	return c.setReasoningSelection(ctx, sel, sel.RuntimeMode)
}

func (c *Conversation) setReasoningSelection(ctx context.Context, sel appwire.Selection, runtime ...string) error {
	if c.Session.Active() != nil {
		return errors.New("finish or cancel the current turn before switching models")
	}
	config := c.CurrentConfig()
	if sel.Provider != "" && sel.Provider != config.ModelProvider {
		var err error
		config, err = config.SelectProvider(sel.Provider)
		if err != nil {
			return err
		}
	}
	sel.Provider, sel.Cloud = config.ModelProvider, config.UsingCloud()
	name, agent, plan := sel.Model, sel.Effort, sel.PlanEffort
	profile, ok := config.Models[name]
	if !ok {
		return errors.New("model is not configured")
	}
	if !profile.Allows(model.ReasoningEffort(agent)) || !profile.Allows(model.ReasoningEffort(plan)) {
		return errors.New("agent or plan reasoning effort is not supported by this model")
	}
	config.CloudWarning = ""
	if sel.Cloud {
		config.DefaultModel, config.CloudError = name, nil
		config.ReasoningEffort, config.PlanEffort = model.ReasoningEffort(agent), model.ReasoningEffort(plan)
		config.CloudPlanDefault = sel.PlanModelDefault
	}
	h := c.Host
	h.Config = config
	next, err := h.model(ctx, name, agent)
	if err != nil {
		return err
	}
	if err := c.Store.SetResolvedSelection(sel, runtime...); err != nil {
		return err
	}
	c.model = next
	c.refreshed.Store(&config)
	return nil
}

func (c *Conversation) CurrentConfig() setting.Config {
	if config := c.refreshed.Load(); config != nil {
		return *config
	}
	config := c.Host.Config
	if provider := c.Store.Meta().Provider; provider != "" && provider != config.ModelProvider {
		if selected, err := config.SelectProvider(provider); err == nil {
			return selected
		}
	}
	return config
}

func (c *Conversation) currentModel(ctx context.Context, name, effort string) (model.LanguageModel, error) {
	h := c.Host
	h.Config = c.CurrentConfig()
	return h.model(ctx, name, effort)
}
