package context

import (
	"context"

	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/pkg/tool"
)

func (s *Service) List(account, current string) tool.Tool {
	return s.contextTool(account, current, "clara__context__list", chatsearch.MessageSearchDescription)
}

func (s *Service) Read(account, current string) tool.Tool {
	return s.contextTool(account, current, "clara__context__read", "Read the latest messages, one message by message_id, its neighbours with around_seq, or a range between exclusive after_seq and before_seq bounds. Continue using offset and quote_offset.")
}

func (s *Service) contextTool(account, current, name, description string) tool.Tool {
	return tool.Func(tool.Definition{Name: name, OutputSchema: tool.ResultSchema[chatsearch.SearchPage](), Description: description, Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, func(ctx context.Context, in chatsearch.MessageSearch) (tool.Result, error) {
		page, err := s.Search.RecallWithReferences(ctx, account, current, in, true)
		if err != nil {
			return tool.Result{}, err
		}
		return tool.JSONResult(page)
	})
}
