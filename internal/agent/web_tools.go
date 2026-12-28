package agent

import (
	"context"
	"errors"
	"fmt"

	"clara/internal/toolchannel"
	"clara/internal/websearch"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

// prepareTools shares a single capability snapshot and recognition caches with this run's children.
// Each external call resolves the account's current channel again before charging.
func (s *Service) prepareTools(ctx context.Context, j *job, checkpoints ...*checkpoint) ([]tool.Tool, func() string, error) {
	channels, catalog, err := s.ToolChannels.AvailableForRun(ctx, j.account)
	if err != nil {
		return nil, nil, err
	}
	j.mcp = newMCPRun(s.ToolChannels, j.account, catalog)
	if j.mcp != nil {
		j.mcp.plan = j.inPlanMode()
		if len(checkpoints) > 0 && checkpoints[0] != nil {
			j.mcp.pin(checkpoints[0])
		}
	}
	j.web, j.documents, j.asr = nil, nil, nil
	if selected, ok := channels[toolchannel.Search]; ok {
		search := accountSearch{channels: s.ToolChannels, account: j.account, selected: selected}
		j.web = search.tools()
	}
	if selected, ok := channels[toolchannel.Document]; ok {
		j.documents = newDocumentSession(s.ToolChannels, j.account, selected.Limits)
	}
	if selected, ok := channels[toolchannel.ASR]; ok {
		j.asr = newASRSession(s.ToolChannels, j.account, selected.Limits)
	}
	tools, cwd := s.assembleTools(*j, checkpoints...)
	tools = j.mcp.appendSearch(tools, codingRole)
	if selected, ok := channels[toolchannel.Speech]; ok {
		tools = append(tools, s.speechTool(*j, selected))
	}
	return tools, cwd, nil
}

type accountSearch struct {
	channels *toolchannel.Service
	account  string
	selected toolchannel.Channel
}

type searchChannelKey struct{}

func (s accountSearch) tools() []tool.Tool {
	items := tool.NewSearch(s).Tools(s.selected.FetchEnabled)
	for i, item := range items {
		items[i] = callTool{Tool: item, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
			channel, err := s.channels.Resolve(ctx, s.account, toolchannel.Search)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			// Validate, bill and execute using the same channel, even after a tier change.
			limits := channel.Limits.Effective()
			current := core.ToolLimitsFrom(ctx)
			current.WebQueryRunes, current.WebResults = limits.WebQueryRunes, limits.WebResults
			ctx = core.WithToolLimits(ctx, current)
			return item.Run(context.WithValue(ctx, searchChannelKey{}, channel), call)
		}}
	}
	return items
}

func (s accountSearch) SearchSyntax() string {
	limits := s.selected.Limits.Effective()
	syntax := fmt.Sprintf("Use up to %d characters per query and request at most %d results.", limits.WebQueryRunes, limits.WebResults)
	if s.selected.Provider == websearch.ProviderDeepSeek {
		syntax += " " + tool.DeepSeekSearchSyntax
	}
	return syntax
}

func (s accountSearch) request(ctx context.Context, kind string, run func(websearch.Provider) (bool, error)) error {
	channel, ok := ctx.Value(searchChannelKey{}).(toolchannel.Channel)
	if !ok {
		return toolchannel.ErrUnavailable
	}
	provider, err := websearch.New(channel.Provider, channel.Endpoint, channel.Secret)
	if err != nil {
		return err
	}
	charge, err := s.channels.Start(ctx, s.account, channel, kind)
	if err != nil {
		return err
	}
	found, err := run(provider)
	var quantity int64
	if found && err == nil {
		quantity = 1
	}
	return errors.Join(err, charge.Finish(ctx, quantity, err))
}

func (s accountSearch) Search(ctx context.Context, request tool.Request) (tool.Response, error) {
	var response tool.Response
	err := s.request(ctx, "web_search", func(provider websearch.Provider) (bool, error) {
		var err error
		response, err = provider.Search(ctx, request)
		return len(response.Results) > 0, err
	})
	return response, err
}

func (s accountSearch) Fetch(ctx context.Context, url string) (tool.Page, error) {
	var page tool.Page
	err := s.request(ctx, "web_fetch", func(provider websearch.Provider) (bool, error) {
		var err error
		page, err = provider.Fetch(ctx, url)
		return page.Content != "", err
	})
	return page, err
}
