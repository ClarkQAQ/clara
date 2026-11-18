package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/logging"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

// ResidentRuntime owns the account agent. Conversation records are retained as
// stable transcript/settings handles for existing clients, never as its runtime.
type ResidentRuntime struct {
	service *Service
	wake    chan struct{}
	workers sync.WaitGroup
}

func (r *ResidentRuntime) Ensure(ctx context.Context, account string) (query.Conversation, error) {
	return r.service.Create(ctx, account, "", true)
}

func (r *ResidentRuntime) Run(ctx context.Context) {
	defer r.workers.Wait()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.dispatch(ctx); err != nil && ctx.Err() == nil {
			r.service.Log.ErrorContext(ctx, "agent dispatch failed", "kind", "clara", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
		}
	}
}

func (r *ResidentRuntime) dispatch(ctx context.Context) error {
	s := r.service
	if err := s.promoteQueues(ctx); err != nil {
		return err
	}
	if err := r.promoteEvents(ctx); err != nil {
		return err
	}
	rows, err := s.DB.Q.AgentRunnableResidentRuns(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		j := job{
			turn: row.RunID, conversation: row.AgentID, account: row.AccountID,
			title: row.Title, cwd: row.Cwd, kind: "clara", retiredMode: row.RetiredMode,
			modelAlias: row.ModelAlias, effort: row.ReasoningEffort,
		}
		run, cancel, ok := s.acquire(ctx, j)
		if !ok {
			continue
		}
		r.workers.Go(func() {
			defer s.release(j, cancel)
			if err := s.execute(run, j, r.stream, r.checkReply); err != nil && run.Err() == nil {
				s.Log.ErrorContext(logging.WithRunID(run, j.turn), "agent run failed", "conversation_id", j.conversation,
					"kind", j.kind, "error_type", fmt.Sprintf("%T", err))
			}
		})
	}
	return nil
}

func (s *Service) acquire(ctx context.Context, j job) (context.Context, context.CancelFunc, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.slotAvailable(j.account) || s.active[j.turn] != nil || s.runningConversations[j.conversation] {
		return nil, nil, false
	}
	run, cancel := context.WithCancel(ctx)
	s.active[j.turn] = cancel
	s.activeAccounts[j.turn] = j.account
	s.runningConversations[j.conversation] = true
	return run, cancel, true
}

// The caller holds mu.
func (s *Service) slotAvailable(account string) bool {
	if len(s.active) >= s.MaxTurns {
		return false
	}
	if s.QuotaConcurrentTurns <= 0 {
		return true
	}
	active := 0
	for _, owner := range s.activeAccounts {
		if owner == account {
			active++
		}
	}
	return active < s.QuotaConcurrentTurns
}

func (s *Service) release(j job, cancel context.CancelFunc) {
	cancel()
	s.mu.Lock()
	delete(s.active, j.turn)
	delete(s.activeAccounts, j.turn)
	delete(s.runningConversations, j.conversation)
	s.mu.Unlock()
	s.signal()
}

func (r *ResidentRuntime) stream(ctx context.Context, j job, state *checkpoint, language model.LanguageModel) error {
	return r.service.streamConversation(ctx, j, state, language, residentRole)
}

func (r *ResidentRuntime) messagingTools(j job, cwd func() string) []tool.Tool {
	return []tool.Tool{
		r.service.manageTool(j), r.service.listModelsTool(),
		r.sendTool(j, cwd), r.reactionTool(j), r.channelsTool(j.account), finishSilentlyTool(),
	}
}

const finishSilentlyToolName = "finish_silently"

func finishSilentlyTool() tool.Tool {
	return tool.Func(tool.Definition{
		Name:        finishSilentlyToolName,
		Description: prompts.MustRender("finish-silently-tool", nil),
		Effects:     []tool.Effect{tool.EffectRead},
	}, func(context.Context, struct{}) (tool.Result, error) {
		result := tool.TextResult("Finished silently.")
		result.StopTurn = true
		return result, nil
	})
}

var errMessageNotSent = errors.New("Clara 已生成回答，但未通过 message_send 发出。请重试或检查模型的工具调用支持。")

type replyReminderPrompt struct {
	MessageID string
	ChannelID string
}

func (r *ResidentRuntime) checkReply(ctx context.Context, j job, state *checkpoint) error {
	if strings.TrimSpace(state.Final) == "" {
		return nil
	}
	input, err := r.service.DB.Q.AgentResidentLatestInput(ctx, query.AgentResidentLatestInputParams{AgentID: j.conversation, RunID: j.turn})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	sent, err := r.service.DB.Q.AgentResidentHasReply(ctx, query.AgentResidentHasReplyParams{ConversationID: j.conversation, After: input.Sequence, TurnID: j.turn})
	if err != nil {
		return err
	}
	if sent != 0 {
		return nil
	}
	if state.ReplyReminderFor == input.Sequence {
		state.Complete = false
		return errMessageNotSent
	}
	text, err := prompts.Render("reply-reminder", replyReminderPrompt{MessageID: input.ID, ChannelID: input.ChannelID})
	if err != nil {
		return err
	}
	state.Complete = false
	state.ReplyReminderFor = input.Sequence
	reminder := model.NewUserMessage(text)
	reminder.Metadata = &model.MessageMetadata{Kind: "reply_reminder", TurnID: j.turn}
	state.History = append(state.History, reminder)
	return nil
}

// Enqueue is also the future tick entry point. No periodic tick is enabled.
func (r *ResidentRuntime) Enqueue(ctx context.Context, account, owner, kind, body, key string) (string, error) {
	if kind != "automation" && kind != "tick" {
		return "", ErrInvalid
	}
	if key == "" {
		key = id.New("event")
	}
	var run string
	err := r.service.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var err error
		run, err = r.enqueue(ctx, tx, account, owner, kind, body, key)
		return err
	})
	if err == nil {
		r.service.Log.DebugContext(logging.WithRunID(ctx, run), "resident event accepted", "conversation_id", owner, "kind", kind)
		r.service.signal()
	}
	return run, err
}

func (r *ResidentRuntime) enqueue(ctx context.Context, tx *sql.Tx, account, owner, kind, body, key string) (string, error) {
	q := query.New(tx)
	c, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: owner})
	if err != nil {
		return "", err
	}
	if c.Kind != "clara" {
		return "", ErrInvalid
	}
	eventID := owner + ":" + kind + ":" + key
	existing, err := q.AgentResidentEvent(ctx, eventID)
	if err == nil {
		if existing.Body != body {
			return "", ErrInvalid
		}
		return existing.RunID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err := r.service.canSubmit(ctx, tx, account, owner); err != nil {
		return "", err
	}
	rewriting, err := contextOperationRunning(ctx, q, owner)
	if err != nil {
		return "", err
	}
	var run string
	if !rewriting {
		run, err = r.eventRun(ctx, tx, c)
		if err != nil {
			return "", err
		}
	}
	err = q.InsertAgentResidentEvent(ctx, query.InsertAgentResidentEventParams{
		ID: eventID, AgentID: owner, RunID: run, Kind: kind, Body: body, CreatedAt: now(),
	})
	return run, err
}

func (r *ResidentRuntime) eventRun(ctx context.Context, tx *sql.Tx, c query.Conversation) (string, error) {
	run, err := query.New(tx).AgentActiveResidentRun(ctx, c.ID)
	if err == nil {
		return run, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	s := r.service
	if s.QuotaConcurrentTurns > 0 {
		active, err := query.New(tx).AgentActiveRunCount(ctx, c.AccountID)
		if err != nil {
			return "", err
		}
		if active >= int64(s.QuotaConcurrentTurns) {
			return "", ErrBusy
		}
	}
	alias := c.ModelAlias
	if s.SelectModel != nil {
		alias, err = s.SelectModel(ctx, tx, c.ModelAlias, c.ReasoningEffort)
		if err != nil {
			return "", err
		}
	}
	run = id.New("resident_run")
	err = query.New(tx).InsertQueuedResidentRun(ctx, query.InsertQueuedResidentRunParams{
		RunID: run, ConversationID: c.ID, StartedAt: now(),
		ModelAlias: alias, ReasoningEffort: c.ReasoningEffort,
	})
	return run, err
}

func (r *ResidentRuntime) promoteEvents(ctx context.Context) error {
	rows, err := r.service.DB.Q.AgentsWithPendingResidentEvents(ctx)
	if err != nil {
		return err
	}
	for _, owner := range rows {
		err := r.service.DB.Transaction(ctx, func(tx *sql.Tx) error {
			q := query.New(tx)
			rewriting, err := contextOperationRunning(ctx, q, owner.AgentID)
			if err != nil || rewriting {
				return err
			}
			if err := r.service.canSubmit(ctx, tx, owner.AccountID, owner.AgentID); err != nil {
				return err
			}
			c, err := q.Conversation(ctx, query.ConversationParams{AccountID: owner.AccountID, ID: owner.AgentID})
			if err != nil {
				return err
			}
			if c.Paused != 0 || c.QueuePaused != 0 {
				return nil
			}
			run, err := r.eventRun(ctx, tx, c)
			if err != nil {
				return err
			}
			if err := q.AssignAgentResidentEvents(ctx, query.AssignAgentResidentEventsParams{RunID: run, AgentID: owner.AgentID}); err != nil {
				return err
			}
			if err := q.SetDeferredResidentChannelTurn(ctx, query.SetDeferredResidentChannelTurnParams{RunID: run, ConversationID: owner.AgentID}); err != nil {
				return err
			}
			count, err := q.AssignDeferredResidentChannelInputs(ctx, query.AssignDeferredResidentChannelInputsParams{RunID: run, ConversationID: owner.AgentID})
			if err != nil || count == 0 {
				return err
			}
			return insertEvent(ctx, tx, owner.AgentID, run, "message", "")
		})
		if err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrConfirmation) && !errors.Is(err, ErrTokenQuota) {
			return err
		}
	}
	return nil
}

func (r *ResidentRuntime) SendChannel(ctx context.Context, account, owner, text, request, binding, reply string, version []byte, files []MessageAttachment) (string, error) {
	return r.service.SendChannel(ctx, account, owner, text, request, binding, reply, version, files)
}
