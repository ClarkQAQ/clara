package coding

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

const omittedImage = "[Image content omitted because this model does not support image input.]"

type capabilityModel struct {
	model.LanguageModel
	profile setting.Model
}

func (m capabilityModel) Capabilities() setting.Model { return m.profile }
func (m capabilityModel) options(call model.Call) model.Call {
	call.ProviderOptions.ReplayReasoning = call.ProviderOptions.ReplayReasoning || m.profile.ReplayReasoning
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
					result.Output = model.ToolResultOutputContentText{Text: media.TextWithPlaceholder(omittedImage)}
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

type configuredTool struct {
	model.AgentTool
	timeout  time.Duration
	parallel bool

	acp map[string]setting.ACP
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
func (t configuredTool) CallTimeout(call model.ToolCall) time.Duration {
	if len(t.acp) > 0 {
		var args struct{ Role string }
		if json.Unmarshal([]byte(call.Input), &args) == nil {
			connect := time.Duration(t.acp[args.Role].ConnectTimeoutSec) * time.Second
			if connect > 0 {
				return max(t.timeout, connect)
			}
		}
	}
	return t.timeout
}

func (t configuredTool) Run(ctx context.Context, call model.ToolCall) (model.ToolResponse, error) {
	if t.timeout > 0 && !t.Info().TaskWait && !t.Info().ManagesTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.CallTimeout(call))
		defer cancel()
	}
	return t.AgentTool.Run(ctx, call)
}
func (c *Conversation) configureTools(items []model.AgentTool, profile setting.Model) []model.AgentTool {
	out := make([]model.AgentTool, 0, len(items))
	settings := c.Host.Config.Tools
	parallel := profile.SupportsParallelToolCalls == nil || *profile.SupportsParallelToolCalls
	for _, item := range items {
		info := item.Info()
		if info.Name == "view" && !profile.Images() {
			continue
		}
		timeout := info.Timeout
		if timeout == 0 {
			timeout = time.Duration(settings.DefaultTimeoutSeconds) * time.Second
		}
		if remote, ok := item.(interface{ MCPServer() string }); ok {
			if server := c.Host.Config.MCP[remote.MCPServer()]; server.ToolTimeoutSec > 0 {
				timeout = time.Duration(server.ToolTimeoutSec) * time.Second
			}
		}
		configured := configuredTool{AgentTool: item, timeout: timeout, parallel: parallel}
		switch info.Name {
		case "clara__subagent__list", "clara__subagent__spawn":
			configured.acp = c.Host.Config.ACP
		case "clara__subagent__close":
			if write := c.Host.Config.Timeouts.SessionWrite(); write > cmp.Or(timeout, core.DefaultToolTimeout) {
				configured.timeout = write
			}
		}
		out = append(out, configured)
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
	staged, err := c.CurrentConfig().StageSelection(c.Store.Meta().Selection(), provider, name, effort, mode == prompt.Plan)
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
	c.cancelSuggestion()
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
