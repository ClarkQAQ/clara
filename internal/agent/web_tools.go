package agent

import (
	"context"
	"errors"

	"clara/internal/toolchannel"
	"clara/internal/websearch"
	"clara/pkg/tool"
)

// prepareTools shares a single capability snapshot and recognition caches with this run's children.
// Each external call resolves the account's current channel again before charging.
func (s *Service) prepareTools(ctx context.Context, j *job, checkpoints ...*checkpoint) ([]tool.Tool, func() string, error) {
	channels, err := s.ToolChannels.Available(ctx, j.account)
	if err != nil {
		return nil, nil, err
	}
	j.web, j.documents, j.asr = nil, nil, nil
	if selected, ok := channels[toolchannel.Search]; ok {
		search := accountSearch{channels: s.ToolChannels, account: j.account, provider: selected.Provider}
		j.web = tool.NewSearch(search).Tools(selected.FetchEnabled)
	}
	if _, ok := channels[toolchannel.Document]; ok {
		j.documents = newDocumentSession(s.ToolChannels, j.account)
	}
	if _, ok := channels[toolchannel.ASR]; ok {
		j.asr = newASRSession(s.ToolChannels, j.account)
	}
	tools, cwd := s.assembleTools(*j, checkpoints...)
	if selected, ok := channels[toolchannel.Speech]; ok {
		tools = append(tools, s.speechTool(*j, selected.Voice.Voices))
	}
	return tools, cwd, nil
}

type accountSearch struct {
	channels          *toolchannel.Service
	account, provider string
}

func (s accountSearch) SearchSyntax() string {
	if s.provider == websearch.ProviderDeepSeek {
		return tool.DeepSeekSearchSyntax
	}
	return ""
}

func (s accountSearch) request(ctx context.Context, kind string, run func(websearch.Provider) (bool, error)) error {
	channel, err := s.channels.Resolve(ctx, s.account, toolchannel.Search)
	if err != nil {
		return err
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
