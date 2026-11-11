package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

func (s *Service) questionTool(j job) tool.Tool {
	base := tool.RequestUserInput(func(context.Context, []tool.Question) (map[string]string, error) { return nil, nil })
	return callTool{Tool: base, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		// Keep the core tool's argument validation and result format.
		validated := tool.RequestUserInput(func(ctx context.Context, questions []tool.Question) (map[string]string, error) {
			sequence, err := s.openQuestion(ctx, j, call.ID, questions)
			if err != nil {
				return nil, err
			}
			return s.waitQuestion(ctx, j, sequence)
		})
		return validated.Run(ctx, call)
	}}
}

func (s *Service) openQuestion(ctx context.Context, j job, call string, questions []tool.Question) (int64, error) {
	var sequence int64
	body, err := json.Marshal(questions)
	if err != nil {
		return 0, err
	}
	err = s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var previous string
		pending, err := query.New(tx).AgentQuestionRequest(ctx, query.AgentQuestionRequestParams{TurnID: j.turn, CallID: call})
		if err == nil {
			sequence, previous = pending.Sequence, pending.Body
		}
		if err == nil {
			if previous != string(body) {
				return ErrInvalid
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		running, err := query.New(tx).AgentRunIsRunning(ctx, j.turn)
		if err != nil {
			return err
		}
		if running == 0 {
			return context.Canceled
		}
		sequence, err = query.New(tx).InsertAgentQuestionEvent(ctx, query.InsertAgentQuestionEventParams{ConversationID: j.conversation, TurnID: j.turn, Body: string(body), CreatedAt: now()})
		if err != nil {
			return err
		}
		if err := query.New(tx).UpsertAgentQuestionWait(ctx, query.UpsertAgentQuestionWaitParams{TurnID: j.turn, ConversationID: j.conversation, CallID: call, Sequence: sequence}); err != nil {
			return err
		}
		rows, err := query.New(tx).AgentQuestionDelegations(ctx, j.turn)
		if err != nil {
			return err
		}
		type notification struct {
			owner string
			event DelegationEvent
		}
		var notifications []notification
		for _, row := range rows {
			n := notification{event: DelegationEvent{ConversationID: j.conversation, TurnID: j.turn, Status: "waiting_for_input", Read: true, QuestionSequence: sequence, Questions: body}}
			n.event.DispatchID, n.owner, n.event.Title, n.event.MessageID = row.ID, row.SourceAgentID, row.TargetTitle, row.MessageID
			notifications = append(notifications, n)
		}
		for _, n := range notifications {
			if err := delegationEvent(ctx, tx, fmt.Sprintf("%s:question:%d", n.event.DispatchID, sequence), n.owner, n.event); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return sequence, err
}

func (s *Service) waitQuestion(ctx context.Context, j job, sequence int64) (map[string]string, error) {
	s.mu.Lock()
	if s.active[j.turn] != nil {
		s.waiting[j.turn] = true
	}
	s.mu.Unlock()
	s.signal()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		var raw string
		answer, err := s.DB.Q.AgentQuestionAnswer(ctx, query.AgentQuestionAnswerParams{TurnID: j.turn, After: sequence})
		if err == nil {
			raw = answer
		}
		if err == nil {
			var answers map[string]string
			if err := json.Unmarshal([]byte(raw), &answers); err != nil {
				return nil, err
			}
			if err := s.resumeQuestion(ctx, j); err != nil {
				return nil, err
			}
			return answers, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

func (s *Service) resumeQuestion(ctx context.Context, j job) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		if !s.waiting[j.turn] || s.slotAvailable(j.account) {
			delete(s.waiting, j.turn)
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// The caller holds mu. Waiting questions retain their run identity, not a slot.
func (s *Service) slotAvailable(account string) bool {
	if len(s.active)-len(s.waiting) >= s.MaxTurns {
		return false
	}
	if s.QuotaConcurrentTurns <= 0 {
		return true
	}
	active := 0
	for turn, owner := range s.activeAccounts {
		if owner == account && !s.waiting[turn] {
			active++
		}
	}
	return active < s.QuotaConcurrentTurns
}

func (s *Service) recoverQuestions(ctx context.Context, j job, state *checkpoint) error {
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ToolName != "request_user_input" {
				continue
			}
			if _, ok := state.Results[call.ToolCallID]; ok {
				continue
			}
			_, err := s.DB.Q.AgentQuestionSequence(ctx, query.AgentQuestionSequenceParams{TurnID: j.turn, CallID: call.ToolCallID})
			if errors.Is(err, sql.ErrNoRows) {
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if err != nil {
				return err
			}
			result, err := s.questionTool(j).Run(ctx, model.ToolCall{ID: call.ToolCallID, Name: call.ToolName, Input: call.Input})
			if err != nil {
				return err
			}
			if state.Results == nil {
				state.Results = map[string]model.Message{}
			}
			state.Results[call.ToolCallID] = model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: result.Content}}}}
		}
	}
	return nil
}
