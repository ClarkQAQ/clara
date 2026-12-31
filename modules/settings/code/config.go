package setting

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"clara/internal/selected/devices/code"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/mcp"
)

type Model struct {
	CloudLimits               *appwire.CloudModelLimits `json:"-"`
	RequestTimeoutMS          *int                      `json:"request_timeout_ms"`
	StreamIdleTimeoutMS       *int                      `json:"stream_idle_timeout_ms"`
	cloudCompaction           *appwire.CloudCompaction
	ReplayReasoning           bool                    `json:"-"`
	ReasoningLabels           map[string]string       `json:"-"`
	ID                        string                  `json:"id"`
	DisplayName               string                  `json:"display_name"`
	Description               string                  `json:"description"`
	AllRequestsPrompt         string                  `json:"all_requests_prompt,omitempty"`
	AgentPrompt               string                  `json:"agent_prompt,omitempty"`
	Priority                  int                     `json:"priority"`
	Visibility                string                  `json:"visibility"`
	ContextWindow             int64                   `json:"context_window"`
	Compaction                Compaction              `json:"compaction"`
	MaxOutputTokens           int64                   `json:"max_output_tokens"`
	InputModalities           []string                `json:"input_modalities"`
	DefaultReasoningLevel     model.ReasoningEffort   `json:"default_reasoning_level"`
	SupportedReasoningLevels  []model.ReasoningEffort `json:"supported_reasoning_levels"`
	DefaultReasoningSummary   string                  `json:"default_reasoning_summary"`
	DefaultVerbosity          model.TextVerbosity     `json:"default_verbosity"`
	SupportsParallelToolCalls *bool                   `json:"supports_parallel_tool_calls"`
	Effort                    model.ReasoningEffort   `json:"-"`
}

func (m Model) WindowTokens() int64 {
	if m.ContextWindow > 0 {
		return m.ContextWindow
	}
	return prompt.DefaultContextWindow
}

func (m Model) Images() bool {
	return m.InputModalities == nil || slices.Contains(m.InputModalities, "image")
}
func (m Model) Levels() []model.ReasoningEffort {
	if m.SupportedReasoningLevels != nil {
		return slices.Clone(m.SupportedReasoningLevels)
	}
	return []model.ReasoningEffort{"", "none", "minimal", "low", "medium", "high", "xhigh", "max"}
}
func (m Model) Allows(e model.ReasoningEffort) bool { return e == "" || slices.Contains(m.Levels(), e) }
func ValidEffort(e model.ReasoningEffort) bool {
	return !strings.ContainsAny(string(e), " \t\r\n") && len(e) < 64
}

type Provider struct {
	implicitModels      bool
	implicitAlias       string
	Name                string            `json:"name"`
	BaseURL             string            `json:"base_url"`
	WireAPI             string            `json:"wire_api"`
	APIKey              string            `json:"api_key"`
	HTTPHeaders         map[string]string `json:"http_headers"`
	EnvHTTPHeaders      map[string]string `json:"env_http_headers"`
	RequestMaxRetries   *int              `json:"request_max_retries"`
	RequestTimeoutMS    *int              `json:"request_timeout_ms"`
	StreamIdleTimeoutMS *int              `json:"stream_idle_timeout_ms"`
	Models              map[string]Model  `json:"models"`
}

type MCP struct {
	Command           string            `json:"command"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env"`
	URL               string            `json:"url"`
	Headers           map[string]string `json:"http_headers"`
	EnvHeaders        map[string]string `json:"env_http_headers"`
	Required          bool              `json:"required"`
	Enabled           *bool             `json:"enabled"`
	ConnectTimeoutSec int               `json:"connect_timeout_sec"`
	ToolTimeoutSec    int               `json:"tool_timeout_sec"`
	ProtocolVersion   string            `json:"protocol_version"`
}

func (m MCP) Server(name, cwd string) mcp.ServerConfig {
	return mcp.ServerConfig{
		Name: name, Command: m.Command, Args: m.Args, Env: m.Env, URL: m.URL,
		Headers: resolveHeaders(m.Headers, m.EnvHeaders), Required: m.Required, Cwd: cwd,
		ProtocolVersion: m.ProtocolVersion,
	}
}

type ACP struct {
	ConnectTimeoutSec int               `json:"connect_timeout_sec"`
	Command           string            `json:"command"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env"`
}
type TUI struct {
	PromptSuggestions *bool                        `json:"prompt_suggestions"`
	ExpandSteps       bool                         `json:"expand_steps"`
	InputBytes        int                          `json:"input_bytes"`
	Color             string                       `json:"color"`
	Markdown          *bool                        `json:"markdown"`
	Animations        *bool                        `json:"animations"`
	ShowTooltips      *bool                        `json:"show_tooltips"`
	ToolOutputLines   *int                         `json:"tool_output_lines"`
	PagerLines        *int                         `json:"pager_lines"`
	StatusLine        []string                     `json:"status_line"`
	Keymap            map[string]map[string]string `json:"keymap"`
}

func (t TUI) PagerPageSize() int {
	if t.PagerLines != nil && *t.PagerLines > 0 {
		return *t.PagerLines
	}
	return 1000
}

type Shell struct {
	BufferBytes    int  `json:"buffer_bytes"`
	TimeoutSeconds *int `json:"timeout_seconds"`
}
type Channel struct {
	RequestTimeoutSeconds   int    `json:"request_timeout_seconds"`
	ProbeTimeoutSeconds     int    `json:"probe_timeout_seconds"`
	HandshakeTimeoutSeconds int    `json:"handshake_timeout_seconds"`
	Enabled                 *bool  `json:"enabled"`
	Provider                string `json:"provider"`
	Endpoint                string `json:"endpoint"`
	APIKey                  string `json:"api_key"`
	Model                   string `json:"model"`
}

type Tools struct {
	Channels              map[string]Channel `json:"channels"`
	OutputBytes           int                `json:"output_bytes"`
	Parallel              int                `json:"parallel"`
	TaskWaitSeconds       int                `json:"task_wait_seconds"`
	TaskConcurrency       int                `json:"task_concurrency"`
	DefaultTimeoutSeconds int                `json:"default_timeout_seconds"`
	Timeouts              map[string]int     `json:"timeouts"`
	Shell                 Shell              `json:"shell"`
	WebSearch             WebSearch          `json:"web_search"`
}
type Images struct {
	MaxDecodePixels int64 `json:"max_decode_pixels"`
	RequestBytes    int   `json:"-"`
	MaxAttachments  int   `json:"max_attachments"`
	MaxSourceBytes  int64 `json:"max_source_bytes"`
	MaxPixels       int64 `json:"max_pixels"`
	MaxDimension    int   `json:"max_dimension"`
	MaxTotalBytes   int   `json:"max_total_bytes"`
}

func (i Images) Defaults() Images {
	if i.MaxSourceBytes == 0 {
		i.MaxSourceBytes = 16 << 20
	}
	i.MaxPixels = cmp.Or(i.MaxPixels, 64_000_000)
	if i.MaxDecodePixels == 0 {
		i.MaxDecodePixels = max(64_000_000, i.MaxPixels)
	}
	i.MaxDimension = cmp.Or(i.MaxDimension, 2048)
	return i
}

func (c Config) ImagesFor(name string) Images {
	name = cmp.Or(name, c.DefaultModel)
	return c.Models[name].ImageLimits(c.Images)
}

func (m Model) ImageLimits(local Images) Images {
	if limits := m.CloudLimits; limits != nil {
		return Images{MaxAttachments: limits.InputImages, MaxSourceBytes: limits.ImageBytes,
			MaxDecodePixels: limits.ImagePixels, MaxPixels: limits.ImageOutputPixels,
			MaxDimension: limits.ImageEdge, RequestBytes: limits.ModelRequestBytes}.Defaults()
	}
	return local.Defaults()
}

func (i Images) ExceedsAttachmentCount(count int) bool {
	return i.MaxAttachments > 0 && count > i.MaxAttachments
}

func (i Images) ExceedsTotalBytes(size int) bool {
	return i.MaxTotalBytes > 0 && size > i.MaxTotalBytes
}

func Enabled(value *bool) bool { return value == nil || *value }

type Config struct {
	Timeouts                  Timeouts `json:"timeouts"`
	CloudProvider             string   `json:"-"`
	CloudError                error    `json:"-"`
	CloudWarning              string   `json:"-"`
	CloudPlanDefault          bool     `json:"-"`
	cloudSession              deviceagent.Session
	RuntimeMode               string                       `json:"runtime_mode"`
	Home                      string                       `json:"-"`
	Theme                     string                       `json:"theme"`
	Resources                 map[string]map[string]string `json:"-"`
	DefaultModel              string                       `json:"model"`
	ModelProvider             string                       `json:"model_provider"`
	ReasoningEffort           model.ReasoningEffort        `json:"model_reasoning_effort"`
	PlanEffort                model.ReasoningEffort        `json:"plan_mode_reasoning_effort"`
	DefaultPlanMode           *bool                        `json:"default_plan_mode"`
	DisablePlanModeOnApproval *bool                        `json:"disable_plan_mode_on_approval"`
	Compaction                Compaction                   `json:"compaction"`
	Providers                 map[string]Provider          `json:"model_providers"`
	MCP                       map[string]MCP               `json:"mcp_servers"`
	ACP                       map[string]ACP               `json:"acp_agents"`
	TUI                       TUI                          `json:"tui"`
	Tools                     Tools                        `json:"tools"`
	Images                    Images                       `json:"images"`
	Sources                   []string                     `json:"-"`
	Origins                   map[string]string            `json:"-"`
	Models                    map[string]Model             `json:"-"`
	userSettings              *settingsSnapshot
	// Connection fields are resolved internal values, never accepted as JSON keys.
	Endpoint string      `json:"-"`
	Protocol string      `json:"-"`
	APIKey   string      `json:"-"`
	Options  LoadOptions `json:"-"`
}

// Compaction uses pointers to distinguish explicit zeroes from inherited values.
type Compaction struct {
	ReserveTokens    *int64 `json:"reserve_tokens"`
	BackgroundTokens *int64 `json:"background_tokens"`
	KeepRecentTokens *int64 `json:"keep_recent_tokens"`
}

func (c Config) CompactionPolicy(m Model) prompt.CompactionPolicy {
	policy := prompt.DefaultCompactionPolicy()
	if m.cloudCompaction != nil {
		policy = prompt.CompactionPolicy(*m.cloudCompaction)
	}
	return prompt.CompactionPolicy{
		ReserveTokens:    *cmp.Or(m.Compaction.ReserveTokens, c.Compaction.ReserveTokens, &policy.ReserveTokens),
		BackgroundTokens: *cmp.Or(m.Compaction.BackgroundTokens, c.Compaction.BackgroundTokens, &policy.BackgroundTokens),
		KeepRecentTokens: *cmp.Or(m.Compaction.KeepRecentTokens, c.Compaction.KeepRecentTokens, &policy.KeepRecentTokens),
	}
}

func (c Config) SelectProvider(name string) (Config, error) {
	p, ok := c.Providers[name]
	if !ok {
		return c, fmt.Errorf("model_provider %q is not configured", name)
	}
	if c.ModelProvider != name {
		c.ReasoningEffort, c.PlanEffort, c.CloudPlanDefault = "", "", false
	}
	c.ModelProvider = name
	c.Models = make(map[string]Model, len(p.Models))
	for id, m := range p.Models {
		m.ID = cmp.Or(m.ID, id)
		m.Effort = m.DefaultReasoningLevel
		if id == c.DefaultModel && c.ReasoningEffort != "" && m.Allows(c.ReasoningEffort) {
			m.Effort = c.ReasoningEffort
		}
		c.Models[id] = m
	}
	return c, nil
}
func (c Config) Reload(ctx context.Context, cwd, root string) (Config, error) {
	if !c.Options.Reload {
		return c, nil
	}
	o := c.Options
	o.Cwd = cwd
	o.Root = root
	return LoadWith(ctx, o)
}
