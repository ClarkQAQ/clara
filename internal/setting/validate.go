package setting

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"clara/pkg/core"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func (c Config) invalid(path, reason string) error {
	return fmt.Errorf("configuration %s: %s: %s", originFor(c.Origins, path), path, reason)
}
func (c Config) validateCompaction(path string, policy Compaction) error {
	for key, value := range map[string]*int64{
		"reserve_tokens":     policy.ReserveTokens,
		"background_tokens":  policy.BackgroundTokens,
		"keep_recent_tokens": policy.KeepRecentTokens,
	} {
		if value != nil && *value < 0 {
			return c.invalid(path+"."+key, "must be nonnegative")
		}
	}
	return nil
}

func (c Config) validatePagerLines() error {
	if c.TUI.PagerLines != nil && *c.TUI.PagerLines <= 0 {
		return c.invalid("tui.pager_lines", "must be a positive integer")
	}
	return nil
}

func (c Config) validate() error {
	if !core.ValidRuntime(c.RuntimeMode) {
		return c.invalid("runtime_mode", "expected swarm, persistent or an empty string")
	}
	if err := c.validateCompaction("compaction", c.Compaction); err != nil {
		return err
	}
	for id, p := range c.Providers {
		path := "model_providers." + id
		if id == "" {
			return c.invalid(path, "provider ID cannot be empty")
		}
		if strings.ContainsAny(p.APIKey, "\r\n") {
			return c.invalid(path+".api_key", "must not contain line breaks")
		}
		if p.BaseURL != "" && !ValidBaseURL(p.BaseURL) {
			return c.invalid(path+".base_url", "must be an HTTP(S) URL without credentials")
		}
		if p.WireAPI != "" && p.WireAPI != "responses" && p.WireAPI != "completions" {
			return c.invalid(path+".wire_api", "must be responses or completions")
		}
		if p.RequestMaxRetries != nil && (*p.RequestMaxRetries < 0 || *p.RequestMaxRetries > 5) {
			return c.invalid(path+".request_max_retries", "must be between 0 and 5")
		}
		if p.RequestTimeoutMS != nil && !validDuration(*p.RequestTimeoutMS, time.Millisecond) || p.StreamIdleTimeoutMS != nil && !validDuration(*p.StreamIdleTimeoutMS, time.Millisecond) {
			return c.invalid(path, "request timeouts must be nonnegative durations in milliseconds")
		}
		for name, m := range p.Models {
			key := path + ".models." + name
			if m.RequestTimeoutMS != nil && !validDuration(*m.RequestTimeoutMS, time.Millisecond) || m.StreamIdleTimeoutMS != nil && !validDuration(*m.StreamIdleTimeoutMS, time.Millisecond) {
				return c.invalid(key, "request timeouts must be nonnegative durations in milliseconds")
			}
			if strings.TrimSpace(name) == "" || m.ContextWindow < 0 || m.MaxOutputTokens < 0 {
				return c.invalid(key, "invalid model name or context/output budget")
			}
			if err := c.validateCompaction(key+".compaction", m.Compaction); err != nil {
				return err
			}
			if m.Visibility != "" && m.Visibility != "list" && m.Visibility != "hidden" {
				return c.invalid(key+".visibility", "must be list or hidden")
			}
			for _, modality := range m.InputModalities {
				if modality != "text" && modality != "image" {
					return c.invalid(key+".input_modalities", "only text and image are supported")
				}
			}
			for i, level := range m.SupportedReasoningLevels {
				if level == "" || !ValidEffort(level) || slices.Contains(m.SupportedReasoningLevels[:i], level) {
					return c.invalid(key+".supported_reasoning_levels", "levels must be unique nonempty identifiers")
				}
			}
			if !ValidEffort(m.DefaultReasoningLevel) || !m.Allows(m.DefaultReasoningLevel) {
				return c.invalid(key+".default_reasoning_level", "must be one of the supported reasoning levels")
			}
			if m.DefaultReasoningSummary != "" && !slices.Contains([]string{"auto", "concise", "detailed", "none"}, m.DefaultReasoningSummary) {
				return c.invalid(key+".default_reasoning_summary", "unsupported summary setting")
			}
			if m.DefaultVerbosity != "" && !slices.Contains([]string{"low", "medium", "high"}, string(m.DefaultVerbosity)) {
				return c.invalid(key+".default_verbosity", "must be low, medium or high")
			}
			if id == c.ModelProvider && name == c.DefaultModel {
				if !m.Allows(c.ReasoningEffort) {
					return c.invalid("model_reasoning_effort", "not supported by the selected model")
				}
				if !m.Allows(c.PlanEffort) {
					return c.invalid("plan_mode_reasoning_effort", "not supported by the selected model")
				}
			}
		}
	}
	if c.ModelProvider != "" && !c.virtualProvider(c.ModelProvider) {
		if _, ok := c.Providers[c.ModelProvider]; !ok {
			return c.invalid("model_provider", "provider is not configured")
		}
	}
	if c.TUI.Color != "" && !slices.Contains([]string{"auto", "always", "never"}, c.TUI.Color) {
		return c.invalid("tui.color", "must be auto, always or never")
	}
	if c.TUI.ToolOutputLines != nil && (*c.TUI.ToolOutputLines < 0 || *c.TUI.ToolOutputLines > 1000) {
		return c.invalid("tui.tool_output_lines", "must be between 0 and 1000")
	}
	if err := c.validatePagerLines(); err != nil {
		return err
	}
	for _, field := range c.TUI.StatusLine {
		if !slices.Contains([]string{"state", "model", "context", "directory", "session_cache_efficiency", "round_cache_efficiency"}, field) {
			return c.invalid("tui.status_line", "unknown status field")
		}
	}
	if err := c.TUI.ValidateKeys(); err != nil {
		return c.invalid("tui.keymap", err.Error())
	}
	for name, value := range map[string]int{
		"tui.input_bytes": c.TUI.InputBytes, "tools.output_bytes": c.Tools.OutputBytes,
		"tools.parallel": c.Tools.Parallel, "tools.task_concurrency": c.Tools.TaskConcurrency,
		"tools.shell.buffer_bytes": c.Tools.Shell.BufferBytes, "tools.web_search.query_runes": c.Tools.WebSearch.QueryRunes,
		"tools.web_search.results": c.Tools.WebSearch.Results,
	} {
		if value < 0 {
			return c.invalid(name, "must be nonnegative")
		}
	}
	if err := c.validateTimeouts(); err != nil {
		return err
	}
	for name, channel := range c.Tools.Channels {
		if !validDuration(channel.RequestTimeoutSeconds, time.Second) {
			return c.invalid("tools.channels."+name, "timeouts must be nonnegative durations in seconds")
		}
	}
	for name, agent := range c.ACP {
		if !validDuration(agent.ConnectTimeoutSec, time.Second) {
			return c.invalid("acp_agents."+name+".connect_timeout_sec", "must be a nonnegative duration in seconds")
		}
	}
	if !validDuration(c.Tools.DefaultTimeoutSeconds, time.Second) {
		return c.invalid("tools.default_timeout_seconds", "must be a nonnegative duration in seconds")
	}
	if !validDuration(c.Tools.WebSearch.RequestTimeoutSeconds, time.Second) {
		return c.invalid("tools.web_search.request_timeout_seconds", "must be a nonnegative duration in seconds")
	}
	if _, err := c.WebSearchProvider(); err != nil {
		return err
	}
	for name, m := range c.MCP {
		if m.ProtocolVersion != "" && !slices.Contains(sdkmcp.SupportedProtocolVersions(), m.ProtocolVersion) {
			return c.invalid("mcp_servers."+name+".protocol_version", "unsupported MCP protocol version")
		}
		if !validDuration(m.ToolTimeoutSec, time.Second) {
			return c.invalid("mcp_servers."+name, "timeouts must be nonnegative durations in seconds")
		}
	}
	i := c.Images.Defaults()
	if i.MaxAttachments < -1 || i.MaxSourceBytes < 1 || i.MaxDecodePixels < 1 || i.MaxPixels < 1 || i.MaxDimension < 1 || i.MaxTotalBytes < -1 {
		return c.invalid("images", "invalid attachment count, dimensions or byte limit")
	}
	return nil
}

func ValidBaseURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil
}
