package server

import (
	"context"

	"clara/internal/agent/host"
	"clara/internal/agent/inspection"
	"clara/internal/composer"
	v1 "clara/internal/rpc/cloud/v1"
	"connectrpc.com/connect"
)

func (s *Server) GetConversationContext(ctx context.Context, req *connect.Request[v1.GetConversationContextRequest]) (*connect.Response[v1.GetConversationContextResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	var choice *composer.ModelSelection
	if selection := req.Msg.ModelSelection; selection != nil {
		choice = &composer.ModelSelection{Alias: selection.Alias, Effort: selection.Effort, RuntimeMode: selection.RuntimeMode}
	}
	var snapshot inspection.ContextInspection
	if req.Msg.SummaryOnly {
		if req.Msg.Before != nil || req.Msg.Version != nil {
			return nil, s.rpcError(ctx, host.ErrInvalid)
		}
		snapshot, err = s.Agents.Inspection.Summary(ctx, account.ID, req.Msg.Id, choice)
	} else {
		snapshot, err = s.Agents.Inspection.Context(ctx, account.ID, req.Msg.Id, choice, req.Msg.Before, req.Msg.Version)
	}
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(asContextInspection(snapshot))
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}

func asContextInspection(snapshot inspection.ContextInspection) *v1.GetConversationContextResponse {
	out := &v1.GetConversationContextResponse{
		CapturedAt: snapshot.InspectedAt, Version: snapshot.Version,
		MessageCount: snapshot.MessageCount, NextBefore: snapshot.Before,
		HasHandoff: snapshot.HasHandoff, Truncated: snapshot.Truncated,
	}
	if snapshot.InspectedAt != 0 {
		out.Runtime = &v1.ConversationContextRuntime{
			Model: snapshot.ModelAlias, ReasoningEffort: snapshot.ReasoningEffort, Mode: snapshot.Mode, RuntimeMode: snapshot.RuntimeMode,
			ContextLimit: positiveContextValue(snapshot.ContextWindow), OutputLimit: positiveContextValue(snapshot.OutputLimit),
			CompactionThresholdTokens: positiveContextValue(snapshot.CompactionThresholdTokens),
			CompactionThresholdBytes:  positiveContextValue(snapshot.CompactionThresholdBytes),
			Running:                   snapshot.Active, OverCompactionThreshold: snapshot.WillCompact,
		}
		if snapshot.InputTokens > 0 {
			out.Runtime.EstimatedInputTokens = &snapshot.InputTokens
			out.Runtime.EstimatedPromptTokens = &snapshot.PromptTokens
			out.Runtime.EstimatedToolTokens = &snapshot.ToolTokens
			out.Runtime.EstimatedMessageTokens = &snapshot.HistoryTokens
		}
	}
	if usage := snapshot.Usage; usage != nil {
		out.RecentUsage = &v1.ConversationContextUsage{
			RunId: usage.RunID, State: usage.State, FinishedAt: usage.FinishedAt,
			Calls: usage.Calls, ReportedCalls: usage.ReportedCalls, CacheReportedCalls: usage.CacheReportedCalls,
			InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens,
			TotalTokens: usage.TotalTokens, CacheReadTokens: usage.CacheReadTokens,
		}
	}
	out.Prompts = asContextPrompts(snapshot.PromptSections)
	out.Injections = asContextPrompts(snapshot.Injections)
	if prefix := snapshot.LastPrefix; prefix != nil {
		out.LastPrefix = &v1.ConversationContextPrefix{
			Reason: prefix.Reason, PreviousMessages: prefix.PreviousMessages, MatchingMessages: prefix.MatchingMessages,
			MatchingTokens: prefix.MatchingTokens, AdditionalTokens: prefix.AdditionalTokens,
			ChangedFragments: prefix.ChangedFragments, ChangedTokens: prefix.ChangedTokens,
		}
	}
	for _, message := range snapshot.Messages {
		row := &v1.ConversationContextMessage{Index: message.Index, Role: message.Role, Kind: message.Kind, Truncated: message.Truncated}
		for _, part := range message.Parts {
			row.Parts = append(row.Parts, &v1.ConversationContextPart{
				Kind: part.Kind, Text: part.Text, ToolName: part.ToolName, CallId: part.CallID,
				Status: part.Status, MediaType: part.MediaType, Filename: part.Filename, Truncated: part.Truncated,
			})
		}
		out.Messages = append(out.Messages, row)
	}
	for _, item := range snapshot.Tools {
		out.Tools = append(out.Tools, &v1.ConversationContextTool{
			Name: item.Name, Description: item.Description, InputSchema: item.InputSchema, Truncated: item.Truncated,
		})
	}
	return out
}

func asContextPrompts(sections []inspection.ContextPromptSection) []*v1.ConversationContextPrompt {
	out := make([]*v1.ConversationContextPrompt, len(sections))
	for i, section := range sections {
		out[i] = &v1.ConversationContextPrompt{
			Kind: section.Kind, Source: section.Source, Scope: section.Scope, Role: section.Role,
			Text: section.Text, Characters: section.Characters, Truncated: section.Truncated,
			Group: section.Group, Operation: section.Operation, Before: positiveContextValue(section.Before),
		}
	}
	return out
}

func positiveContextValue(value int64) *int64 {
	if value <= 0 {
		return nil
	}
	return &value
}
