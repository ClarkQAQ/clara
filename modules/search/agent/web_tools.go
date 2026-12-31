package web

import (
	"context"
	"errors"
	"fmt"

	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/search/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/web"
)

type AccountSearch struct {
	Channels *toolchannel.Service
	Account  string
	Selected toolchannel.Channel
}

type searchChannelKey struct{}

func (s AccountSearch) Tools() []tool.Tool {
	items := web.NewSearch(s).Tools(s.Selected.FetchEnabled)
	timeout := s.Selected.EffectiveLimits().WebTimeout
	for i, item := range items {
		items[i] = tool.ManagedTimeout(tool.WithRun(tool.WithTimeout(item, timeout), func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
			channel, err := s.Channels.Resolve(ctx, s.Account, toolchannel.Search)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			// Validate, bill and execute using the same channel, even after a tier change.
			limits := channel.EffectiveLimits()
			ctx, cancel := context.WithTimeout(ctx, limits.WebTimeout)
			defer cancel()
			current := core.ToolLimitsFrom(ctx)
			current.WebQueryRunes, current.WebResults = limits.WebQueryRunes, limits.WebResults
			ctx = core.WithToolLimits(ctx, current)
			return item.Run(context.WithValue(ctx, searchChannelKey{}, channel), call)
		}))
	}
	return items
}

func (s AccountSearch) SearchSyntax() string {
	limits := s.Selected.EffectiveLimits()
	syntax := fmt.Sprintf("Use up to %d characters per query and request at most %d results.", limits.WebQueryRunes, limits.WebResults)
	if s.Selected.Provider == websearch.ProviderDeepSeek {
		syntax += " " + web.DeepSeekSearchSyntax
	}
	return syntax
}

func (s AccountSearch) request(ctx context.Context, kind string, run func(websearch.Provider) (bool, error)) error {
	channel, ok := ctx.Value(searchChannelKey{}).(toolchannel.Channel)
	if !ok {
		return toolchannel.ErrUnavailable
	}
	provider, err := websearch.New(channel.Provider, channel.Endpoint, channel.Secret)
	if err != nil {
		return err
	}
	charge, err := s.Channels.Start(ctx, s.Account, channel, kind)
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

func (s AccountSearch) Search(ctx context.Context, request web.Request) (web.Response, error) {
	var response web.Response
	err := s.request(ctx, "web_search", func(provider websearch.Provider) (bool, error) {
		var err error
		response, err = provider.Search(ctx, request)
		return len(response.Results) > 0, err
	})
	return response, err
}

func (s AccountSearch) Fetch(ctx context.Context, url string) (web.Page, error) {
	var page web.Page
	err := s.request(ctx, "web_fetch", func(provider websearch.Provider) (bool, error) {
		var err error
		page, err = provider.Fetch(ctx, url)
		return page.Content != "", err
	})
	return page, err
}
