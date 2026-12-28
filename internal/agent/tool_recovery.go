package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	"clara/internal/agent/prompts"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

// ToolBoundaryEvent marks the first tool call durably recorded in an ordinary turn.
const ToolBoundaryEvent = "tool.boundary"

var (
	toolNotDispatched  = prompts.MustRender("tool-not-dispatched", nil)
	toolResultLost     = prompts.MustRender("tool-result-lost", nil)
	toolOutcomeUnknown = prompts.MustRender("tool-outcome-unknown", nil)
)

func providerToolPart(part model.StreamPart) (string, bool) {
	if call, ok := model.AsContentType[model.ToolCallContent](part.Content); ok && call.ProviderExecuted {
		return call.ToolCallID, true
	}
	if result, ok := model.AsContentType[model.ToolResultContent](part.Content); ok && result.ProviderExecuted {
		return result.ToolCallID, true
	}
	return part.ID, part.ProviderExecuted
}

func providerToolsSaved(messages []model.Message, observed map[string]struct{}) bool {
	for _, entry := range messages {
		for _, part := range entry.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && call.ProviderExecuted {
				delete(observed, call.ToolCallID)
			}
		}
	}
	return len(observed) == 0
}

func (s *Service) recordProviderToolBoundary(ctx context.Context, j job, state *checkpoint) error {
	// Provider-side work can arrive just as Stop transitions the run. Save the
	// evidence before the worker releases the run to stop finalization.
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	firstToolBoundary := state.ToolBoundary == nil || !*state.ToolBoundary
	state.ToolBoundary, state.RecoveryBlocked = new(true), true
	return s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(write, tx, j.conversation); err != nil {
			return err
		}
		current, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.StateIn(run.StateRunning, run.StateStopping)).Only(write)
		if err != nil {
			return err
		}
		if err := writeCheckpointForState(write, s.DB, tx, j, state, current.State); err != nil {
			return err
		}
		if firstToolBoundary {
			return insertEvent(write, s.DB, tx, j.conversation, j.turn, ToolBoundaryEvent, "")
		}
		return nil
	})
}

func (state *checkpoint) savedToolResult(id string) model.ToolResultPart {
	message := state.Results[id]
	if message.Role == model.MessageRoleTool && len(message.Content) == 1 {
		part, ok := model.AsMessagePart[model.ToolResultPart](message.Content[0])
		if ok && !part.ProviderExecuted && part.ToolCallID == id {
			return part
		}
	}
	return model.ToolResultPart{}
}

func (state *checkpoint) saveToolResult(result model.ToolResultPart) {
	if state.Results == nil {
		state.Results = make(map[string]model.Message)
	}
	state.Results[result.ToolCallID] = model.Message{
		Role: model.MessageRoleTool, Content: []model.MessagePart{result},
	}
}

func localTaskTool(name string) bool {
	if tool.SubagentTool(name) {
		return true
	}
	switch name {
	case "spawn_agent", "subagent_task", "send_message", "followup_task", "wait_agent", "list_agents", "close_agent", "interrupt_agent":
		return true
	}
	return false
}

func (state *checkpoint) interruptedToolResult(call model.ToolCallPart) (model.ToolResultPart, bool) {
	if saved := state.savedToolResult(call.ToolCallID); saved.Output != nil {
		return saved, false
	}
	detail := toolNotDispatched
	unknown := false
	switch {
	case localTaskTool(call.ToolName), call.ToolName == "sleep", tool.IsQuestion(call.ToolName),
		call.ToolName == "compress_context", call.ToolName == "fold_context", call.ToolName == faceExpressionToolName,
		call.ToolName == skipReplyToolName:
		detail = toolResultLost
	case state.Effects[call.ToolCallID]:
		detail, unknown = toolOutcomeUnknown, true
	case state.ReadCalls[call.ToolCallID], state.ReadCalls == nil:
		// Older checkpoints did not record which calls could run without an effect marker.
		detail = toolResultLost
	}
	return model.ToolResultPart{
		ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentError{Error: errors.New(detail)},
	}, unknown
}

func (state *checkpoint) recoverPending() bool {
	seen := make(map[string]bool)
	providerCalls := make(map[string]bool)
	var unknown bool
	var finalText strings.Builder
	hasLocalCalls := false
	for _, message := range pairedProviderTools(state.Staged) {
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
				if call.ToolName == "codemode" && len(state.Script) > 0 && state.savedToolResult(call.ToolCallID).Output == nil {
					continue
				}
				hasLocalCalls = true
				result, uncertain := state.interruptedToolResult(call)
				if call.ToolName == "message_send" {
					state.recordAcceptedReply(result)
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
		if effect && !seen[id] && !providerCalls[id] && state.savedToolResult(id).Output == nil {
			unknown = true
		}
	}
	if state.StagedFinal && !hasLocalCalls {
		state.Final, state.Complete = finalText.String(), true
	}
	state.clearStaged()
	return unknown
}

func (state *checkpoint) clearStaged() {
	state.Staged, state.Results, state.Effects, state.ReadCalls, state.StagedFinal = nil, nil, nil, nil, false
	state.StagedQuestionUsage = nil
	state.StagedReplyInputID = 0
}

func (s *Service) recoverToolEffects(ctx context.Context, client *ent.Client, j job, state *checkpoint) error {
	return s.recoverCalendarMutations(ctx, client, j, state)
}

func recoverStoppedQuestions(ctx context.Context, client *ent.Client, turn string, state *checkpoint) error {
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || call.ToolName != questionToolName || state.savedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			question, err := readQuestion(ctx, client, turn, call.ToolCallID)
			if ent.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			answers := question.Answers
			if question.DeadlineMs > 0 {
				result, err := asyncQuestionResult(question.Sequence)
				if err != nil {
					return err
				}
				answers = result.Content
			}
			if answers != "" {
				state.saveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: answers}})
			}
		}
	}
	return nil
}

func (s *Service) finishStoppedTurn(ctx context.Context, tx *ent.Tx, j job, current *ent.Run) error {
	state, err := readRunCheckpoint(ctx, tx.Client(), j.conversation, current.Checkpoint)
	if err != nil {
		return err
	}
	if err := recoverDeliveries(ctx, tx.Client(), j.turn, state); err != nil {
		return err
	}
	if err := s.recoverToolEffects(ctx, tx.Client(), j, state); err != nil {
		return err
	}
	if err := recoverStoppedQuestions(ctx, tx.Client(), j.turn, state); err != nil {
		return err
	}
	if err := s.settleOpenActivities(ctx, tx, j, state); err != nil {
		return err
	}
	previous := *state
	state.Script = nil
	status, detail := string(run.StateStopped), ""
	if state.recoverPending() {
		status, detail = string(run.StateInterrupted), storedStatus("operation_outcome_unknown", "The outcome of an operation is unknown. Verify it before confirming to continue.")
	}
	if state.DeviceUnknown {
		status, detail = string(run.StateInterrupted), desktopUnknownStatus()
	}
	state.Rewrite = nil
	if len(state.PromptWindow) > core.MaxContextStateBytes {
		state.PromptWindow = nil
	}
	err = finishTurnForState(ctx, s.DB, tx, j, state, status, detail, run.StateStopping)
	if !errors.Is(err, errAgentContextLimit) {
		return err
	}
	// The size check happens before writing. Retry without the entire staged exchange.
	if j.kind == "ordinary" && toolExchange(previous.Staged) {
		state.ToolBoundary, state.RecoveryBlocked = new(true), true
	}
	state.History, state.Final, state.Complete = previous.History, previous.Final, previous.Complete
	return finishTurnForState(ctx, s.DB, tx, j, state, status, detail, run.StateStopping)
}

// Provider tools use assistant message parts for both sides of the exchange.
func pairedProviderTools(messages []model.Message) []model.Message {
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
