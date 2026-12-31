package toolset

import (
	"context"
	"errors"
	"slices"
	"strings"

	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/channels/cloud/tools"
	mcptools "clara/internal/selected/chat/agent/mcp"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/media/agent/recognition"
	"clara/internal/selected/search/agent"
	"clara/pkg/tool"
)

// PrepareTools shares a single capability snapshot and recognition caches with this run's children.
// Each external call resolves the account's current channel again before charging.
func (s *Service) PrepareTools(ctx context.Context, j *turnstate.Job, checkpoints ...*checkpoint.State) ([]tool.Tool, func() string, error) {
	channels, catalog, err := s.ToolChannels.AvailableForRun(ctx, j.Account)
	if err != nil {
		return nil, nil, err
	}
	j.MCP = mcptools.New(s.ToolChannels, j.Account, catalog)
	if j.MCP != nil {
		j.MCP.Plan = j.InPlanMode()
		if len(checkpoints) > 0 && checkpoints[0] != nil {
			j.MCP.Pin(&checkpoints[0].MCPBindings)
		}
	}
	j.Web, j.Documents, j.ASR = nil, nil, nil
	if selected, ok := channels[toolchannel.Search]; ok {
		search := web.AccountSearch{Channels: s.ToolChannels, Account: j.Account, Selected: selected}
		j.Web = search.Tools()
	}
	if selected, ok := channels[toolchannel.Document]; ok {
		j.Documents = recognition.NewDocumentSession(s.ToolChannels, j.Account, selected.EffectiveLimits())
	}
	if selected, ok := channels[toolchannel.ASR]; ok {
		j.ASR = recognition.NewASRSession(s.ToolChannels, j.Account, selected.EffectiveLimits())
	}
	tools, cwd := s.Assemble(*j, checkpoints...)
	if !j.Temporary && s.AutomationSecrets != nil {
		if err := automations.RequireAutomationAccount(ctx, s.DB.Client, j.Account); err != nil {
			if !errors.Is(err, host.ErrPersonalAgent) && !errors.Is(err, automations.ErrAutomationAccountInactive) {
				return nil, nil, err
			}
			tools = slices.DeleteFunc(tools, func(item tool.Tool) bool {
				return strings.HasPrefix(item.Info().Name, "clara__automation__")
			})
		}
	}
	tools = j.MCP.AppendTools(tools, roles.CodingRole)
	if selected, ok := channels[toolchannel.Speech]; ok {
		tools = append(tools, s.Speech.SpeechTool(*j, selected))
	}
	j.ImageTimeout = 0
	if selected, ok := channels[toolchannel.Image]; ok {
		j.ImageTimeout = selected.EffectiveLimits().ImageTimeout
		tools = append(tools, s.ImageTools.ImageTool(*j, cwd))
	}
	return tools, cwd, nil
}
