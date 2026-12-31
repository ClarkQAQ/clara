package checkpoint

import (
	"errors"
	"strings"

	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/pkg/core"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
	"clara/pkg/tool/subagent"
)

// ToolBoundaryEvent marks the first tool call durably recorded in an ordinary turn.
const ToolBoundaryEvent = "tool.boundary"

var (
	ToolNotDispatched  = prompts.MustRender("tool-not-dispatched", nil)
	ToolResultLost     = prompts.MustRender("tool-result-lost", nil)
	ToolOutcomeUnknown = prompts.MustRender("tool-outcome-unknown", nil)
)

func (state *State) SavedToolResult(id string) model.ToolResultPart {
	message := state.Results[id]
	if message.Role == model.MessageRoleTool && len(message.Content) == 1 {
		part, ok := model.AsMessagePart[model.ToolResultPart](message.Content[0])
		if ok && !part.ProviderExecuted && part.ToolCallID == id {
			return part
		}
	}
	return model.ToolResultPart{}
}

func (state *State) SaveToolResult(result model.ToolResultPart) {
	if state.Results == nil {
		state.Results = make(map[string]model.Message)
	}
	state.Results[result.ToolCallID] = model.Message{
		Role: model.MessageRoleTool, Content: []model.MessagePart{result},
	}
}

func LocalTaskTool(name string) bool {
	return subagent.IsTool(name)
}

// RecoveryError records the guidance the model receives when a tool result is unavailable.
func RecoveryError(message string) model.ToolResultOutputContentError {
	return model.ToolResultOutputContentError{Error: errors.New(message)}
}

func (state *State) interruptedToolResult(call model.ToolCallPart) (model.ToolResultPart, bool) {
	if saved := state.SavedToolResult(call.ToolCallID); saved.Output != nil {
		return saved, false
	}
	detail := ToolNotDispatched
	unknown := false
	switch {
	case LocalTaskTool(call.ToolName), call.ToolName == "clara__runtime__sleep", questiontool.IsTool(call.ToolName),
		call.ToolName == "clara__context__compress", call.ToolName == "clara__context__fold", call.ToolName == msgcontract.FaceExpressionToolName,
		call.ToolName == msgcontract.SkipReplyToolName:
		detail = ToolResultLost
	case state.Effects[call.ToolCallID]:
		detail, unknown = ToolOutcomeUnknown, true
	case state.ReadCalls[call.ToolCallID], state.ReadCalls == nil:
		// Older checkpoints did not record which calls could run without an effect marker.
		detail = ToolResultLost
	}
	return model.ToolResultPart{ToolCallID: call.ToolCallID, Output: RecoveryError(detail)}, unknown
}

func (state *State) RecoverPending() bool {
	seen := make(map[string]bool)
	providerCalls := make(map[string]bool)
	var unknown bool
	var finalText strings.Builder
	hasLocalCalls := false
	for _, message := range PairedProviderTools(state.Staged) {
		if message.Role == model.MessageRoleUser && message.Metadata != nil && message.Metadata.Kind == "context" {
			state.History = append(state.History, message)
		}
		if message.Role != model.MessageRoleAssistant {
			continue
		}
		assistant := message
		assistant.Content = make([]model.MessagePart, 0, len(message.Content))
		results := model.Message{Role: model.MessageRoleTool}
		for _, part := range message.Content {
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && !result.ProviderExecuted {
				continue
			}
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && call.ProviderExecuted {
				providerCalls[call.ToolCallID] = true
			} else if ok {
				if call.ToolCallID == "" || seen[call.ToolCallID] {
					continue
				}
				seen[call.ToolCallID] = true
				if call.ToolName == "codemode" && len(state.Script) > 0 && state.SavedToolResult(call.ToolCallID).Output == nil {
					continue
				}
				hasLocalCalls = true
				result, uncertain := state.interruptedToolResult(call)
				if call.ToolName == "clara__message__send" {
					state.RecordAcceptedReply(result)
				}
				unknown = unknown || uncertain
				results.Content = append(results.Content, result)
			}
			if text, ok := model.AsMessagePart[model.TextPart](part); ok {
				finalText.WriteString(text.Text)
			}
			assistant.Content = append(assistant.Content, part)
		}
		if len(assistant.Content) > 0 {
			state.History = append(state.History, assistant)
		}
		if len(results.Content) > 0 {
			state.History = append(state.History, results)
		}
	}
	var confirmed map[string]core.ScriptReceipt
	if len(state.Script) > 0 && len(state.Effects) > 0 {
		confirmed = core.SavedScriptReceipts(state.Script)
	}
	for id, effect := range state.Effects {
		if _, ok := confirmed[id]; ok {
			continue
		}
		if effect && !seen[id] && !providerCalls[id] && state.SavedToolResult(id).Output == nil {
			unknown = true
		}
	}
	if state.StagedFinal && !hasLocalCalls {
		state.Final, state.Complete = finalText.String(), true
	}
	state.ClearStaged()
	return unknown
}

func (state *State) ClearStaged() {
	state.Staged, state.Results, state.Effects, state.ReadCalls, state.StagedFinal = nil, nil, nil, nil, false
	state.StagedQuestionUsage = nil
	state.StagedReplyInputID = 0
}

func (state *State) RecoverPendingInterruption() string {
	unknown := state.RecoverPending()
	if state.DeviceUnknown {
		return DesktopUnknownStatus()
	}
	if unknown {
		return host.StoredStatus("execution_interrupted", "An operation started but its outcome is unknown. Check the device or channel before sending a new message.")
	}
	return ""
}

// Provider tools use assistant message parts for both sides of the exchange.
func PairedProviderTools(messages []model.Message) []model.Message {
	var filtered []model.Message
	for i, message := range messages {
		var calls, results map[string]int
		hasProviderPart := false
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && call.ProviderExecuted {
				if calls == nil {
					calls = make(map[string]int)
				}
				calls[call.ToolCallID]++
				hasProviderPart = true
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && result.ProviderExecuted {
				if results == nil {
					results = make(map[string]int)
				}
				results[result.ToolCallID]++
				hasProviderPart = true
			}
		}
		if !hasProviderPart {
			if filtered != nil {
				filtered = append(filtered, message)
			}
			continue
		}
		if filtered == nil {
			filtered = make([]model.Message, 0, len(messages))
			filtered = append(filtered, messages[:i]...)
		}
		parts := make([]model.MessagePart, 0, len(message.Content))
		paired := func(id string) bool {
			return message.Role == model.MessageRoleAssistant && id != "" && calls[id] == 1 && results[id] == 1
		}
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && call.ProviderExecuted && !paired(call.ToolCallID) {
				continue
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && result.ProviderExecuted && !paired(result.ToolCallID) {
				continue
			}
			parts = append(parts, part)
		}
		if len(parts) > 0 {
			message.Content = parts
			filtered = append(filtered, message)
		}
	}
	if filtered == nil {
		return messages
	}
	return filtered
}
