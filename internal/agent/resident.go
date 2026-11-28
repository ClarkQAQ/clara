package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"clara-cloud/ent"
	conv "clara-cloud/ent/conversation"
	"clara-cloud/ent/message"
	"clara-cloud/ent/predicate"
	"clara-cloud/ent/residentagent"
	"clara-cloud/ent/residentevent"
	"clara-cloud/ent/run"
	"clara-cloud/ent/submission"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/id"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	entsql "entgo.io/ent/dialect/sql"
)

// DefaultPersonalAgentName is the initial name of an account's personal Agent.
const DefaultPersonalAgentName = "Clara"

const personalAgentNameChangedEvent = "profile.name_changed"

type personalAgentNameChange struct {
	PreviousName string `json:"previous_name"`
	Name         string `json:"name"`
}

func (s *Service) recordPersonalAgentNameChange(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, previousName string) error {
	if conversation.Kind != conv.KindClara || conversation.Title == previousName {
		return nil
	}
	agentID, err := residentIdentity(ctx, tx.Client(), conversation.ID)
	if err != nil {
		return err
	}
	body, err := json.Marshal(personalAgentNameChange{PreviousName: previousName, Name: conversation.Title})
	if err != nil {
		return err
	}
	if err := tx.ResidentEvent.Create().SetKey(id.New("event")).SetAgentID(agentID).SetRunID("").
		SetKind(personalAgentNameChangedEvent).SetBody(string(body)).SetCreatedAt(now()).Exec(ctx); err != nil {
		return err
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			s.signal()
			return nil
		})
	})
	return nil
}

// ResidentRuntime owns the account agent. Conversation records are retained as
// stable transcript/settings handles for existing clients, never as its runtime.
type ResidentRuntime struct {
	service *Service
	wake    chan struct{}
	workers sync.WaitGroup
}

func (r *ResidentRuntime) Ensure(ctx context.Context, account string) (*ent.Conversation, error) {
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
	rows, err := s.DB.Client.Run.Query().Where(run.KindEQ(run.KindClara), dispatchableRunState(),
		run.HasConversationWith(conv.Not(conv.HasRunsWith(unconfirmedRun())), conv.HasResidentAgents()),
		run.Or(run.HasResidentRetiredRuns(), run.HasConversationWith(conv.HasResidentAgentsWith(residentagent.PausedEQ(false))))).
		WithConversation().WithResidentRetiredRuns().Order(ent.Asc(run.FieldStartedAt, run.FieldID)).All(entstore.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	for _, row := range rows {
		chat := row.Edges.Conversation
		if chat == nil {
			continue
		}
		j := job{
			turn: row.ID, conversation: chat.ID, account: chat.AccountID,
			title: chat.Title, cwd: chat.Cwd, kind: "clara",
			modelAlias: row.ModelAlias, effort: row.ReasoningEffort,
		}
		if row.Edges.ResidentRetiredRuns != nil {
			j.retiredMode = string(row.Edges.ResidentRetiredRuns.Reason)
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
	limits := s.Limits()
	if len(s.active) >= limits.MaxConcurrentTurns {
		return false
	}
	if limits.QuotaConcurrentTurns <= 0 {
		return true
	}
	active := 0
	for _, owner := range s.activeAccounts {
		if owner == account {
			active++
		}
	}
	return active < limits.QuotaConcurrentTurns
}

func (s *Service) release(j job, cancel context.CancelFunc) {
	cancel()
	s.mu.Lock()
	delete(s.active, j.turn)
	delete(s.activeAccounts, j.turn)
	delete(s.runningConversations, j.conversation)
	stopping := s.stoppingTurns[j.turn]
	s.mu.Unlock()
	if stopping.turn != "" {
		s.settleStoppingTurn(stopping)
	}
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

var errMessageNotSent = errors.New("The reply was not sent with message_send. Retry or check the model's tool support.")

type replyReminderPrompt struct {
	MessageID string
	ChannelID string
}

func (r *ResidentRuntime) checkReply(ctx context.Context, j job, state *checkpoint) error {
	if strings.TrimSpace(state.Final) == "" {
		return nil
	}
	client := r.service.DB.Client
	events, err := client.ResidentEvent.Query().Where(residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(true),
		residentevent.MessageIDNEQ(""), residentevent.HasAgentWith(residentagent.ConversationIDEQ(j.conversation))).
		Order(ent.Desc(residentevent.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	var input *ent.Message
	for _, event := range events {
		input, err = replyMessage(ctx, client, j.conversation, event.MessageID)
		if err == nil {
			break
		}
		if !ent.IsNotFound(err) {
			return err
		}
	}
	if input == nil {
		return nil
	}
	sent, err := client.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.IDGT(input.ID),
		message.TurnIDEQ(j.turn), message.RoleEQ("assistant"), message.DeliveryStateNotIn("", wire.DeliveryQuoteUnavailable)).Exist(ctx)
	if err != nil {
		return err
	}
	if sent {
		return nil
	}
	if state.ReplyReminderFor == input.ID {
		state.Complete = false
		return errMessageNotSent
	}
	text, err := prompts.Render("reply-reminder", replyReminderPrompt{MessageID: messageReference(input), ChannelID: modelChannelReference(input.ChannelID)})
	if err != nil {
		return err
	}
	state.Complete = false
	state.ReplyReminderFor = input.ID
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
	err := r.service.DB.Write(ctx, func(tx *ent.Tx) error {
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

func (r *ResidentRuntime) enqueue(ctx context.Context, tx *ent.Tx, account, owner, kind, body, key string) (string, error) {
	if _, err := r.service.DB.LockAccount(ctx, tx, account); err != nil {
		return "", err
	}
	c, err := lockOwnedConversation(ctx, r.service.DB, tx, account, owner)
	if err != nil {
		return "", err
	}
	if c.Kind != "clara" {
		return "", ErrInvalid
	}
	legacyID := owner + ":" + kind + ":" + key
	eventID := id.Derive("event", "resident", legacyID)
	existing, err := tx.ResidentEvent.Query().Where(residentevent.KeyIn(eventID, legacyID)).Only(ctx)
	if err == nil {
		if existing.Body != body {
			return "", ErrInvalid
		}
		return existing.RunID, nil
	}
	if !ent.IsNotFound(err) {
		return "", err
	}
	if err := r.service.canSubmit(ctx, tx, account, owner); err != nil {
		return "", err
	}
	rewriting, err := contextOperationRunning(ctx, tx.Client(), owner)
	if err != nil {
		return "", err
	}
	var run string
	if !rewriting && !c.QueuePaused {
		run, err = r.eventRun(ctx, tx, c)
		if err != nil {
			return "", err
		}
	}
	agentID, err := residentIdentity(ctx, tx.Client(), owner)
	if err != nil {
		return "", err
	}
	err = tx.ResidentEvent.Create().SetKey(eventID).SetAgentID(agentID).SetRunID(run).
		SetKind(kind).SetBody(body).SetCreatedAt(now()).Exec(ctx)
	return run, err
}

func (r *ResidentRuntime) eventRun(ctx context.Context, tx *ent.Tx, c *ent.Conversation) (string, error) {
	run, err := activeRunID(ctx, tx.Client(), c.ID)
	if err == nil {
		return run, nil
	}
	if !ent.IsNotFound(err) {
		return "", err
	}
	s := r.service
	if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
		active, err := activeRunCount(ctx, tx.Client(), c.AccountID)
		if err != nil {
			return "", err
		}
		if active >= limit {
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
	_, err = createQueuedRun(ctx, tx, c, run, alias, c.ReasoningEffort, false)
	if err == nil {
		s.DB.NotifyAccountActivityAfterCommit(tx, c.AccountID)
	}
	return run, err
}

func residentIdentity(ctx context.Context, client *ent.Client, conversation string) (int64, error) {
	return client.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(conversation)).OnlyID(ctx)
}

func addRunInput(ctx context.Context, tx *ent.Tx, input *ent.Message, turn string, knowledgeEdit bool) error {
	if err := tx.TurnInput.Create().SetTurnID(turn).SetMessageID(input.ID).SetKnowledgeEdit(knowledgeEdit).Exec(ctx); err != nil {
		return err
	}
	current, err := tx.Run.Get(ctx, turn)
	if err != nil || current.Kind != run.KindClara {
		return err
	}
	return addResidentInput(ctx, tx, input, turn)
}

func addResidentInput(ctx context.Context, tx *ent.Tx, input *ent.Message, turn string) error {
	return upsertResidentInput(ctx, tx, input.ConversationID, input.Key, input.Role, turn, input.CreatedAt)
}

func upsertResidentInput(ctx context.Context, tx *ent.Tx, conversation, key, kind, turn string, created int64) error {
	agentID, err := residentIdentity(ctx, tx.Client(), conversation)
	if err != nil {
		return err
	}
	return tx.ResidentEvent.Create().SetKey(key).SetAgentID(agentID).SetRunID(turn).
		SetKind(kind).SetMessageID(key).SetCreatedAt(created).
		OnConflictColumns(residentevent.FieldKey).Update(func(update *ent.ResidentEventUpsert) {
		update.SetRunID(turn).SetDelivered(false)
	}).Exec(ctx)
}

func (r *ResidentRuntime) promoteEvents(ctx context.Context) error {
	s := r.service
	eligible := []predicate.ResidentEvent{residentevent.RunIDEQ(""), residentevent.DeliveredEQ(false), residentevent.KindNEQ("goal"),
		residentevent.Or(residentevent.MessageIDEQ(""), residentevent.And(residentevent.KindEQ("channel"), withoutResidentSubmission()))}
	rows, err := s.DB.ResidentAgent.Query().Where(residentagent.PausedEQ(false), residentagent.HasResidentEventsWith(eligible...),
		residentagent.HasConversationWith(conv.PausedEQ(false), conv.QueuePausedEQ(false),
			conv.Not(conv.HasRunsWith(run.StateEQ(run.StateStopping))),
			conv.Not(conv.HasContextOperationsWith(activeContextOperationState())))).
		All(entstore.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	for _, owner := range rows {
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, owner.AccountID); err != nil {
				return ent.MaskNotFound(err)
			}
			c, err := lockOwnedConversation(ctx, s.DB, tx, owner.AccountID, owner.ConversationID)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			if c.Paused || c.QueuePaused {
				return nil
			}
			if err := ensureNotStopping(ctx, tx, c.ID); err != nil {
				return err
			}
			rewriting, err := contextOperationRunning(ctx, tx.Client(), c.ID)
			if err != nil || rewriting {
				return err
			}
			pending, err := tx.ResidentEvent.Query().Where(eligible...).Where(residentevent.AgentIDEQ(owner.ID)).
				Order(ent.Asc(residentevent.FieldID)).All(ctx)
			if err != nil || len(pending) == 0 {
				return err
			}
			if err := s.canSubmit(ctx, tx, owner.AccountID, c.ID); err != nil {
				return err
			}
			turn, err := r.eventRun(ctx, tx, c)
			if err != nil {
				return err
			}
			var channelInputs bool
			for _, item := range pending {
				if item.MessageID == "" {
					if err := tx.ResidentEvent.UpdateOneID(item.ID).SetRunID(turn).Exec(ctx); err != nil {
						return err
					}
					continue
				}
				incoming, err := replyMessage(ctx, tx.Client(), c.ID, item.MessageID)
				if err != nil {
					return err
				}
				if err := tx.Message.Update().Where(messageBatchRows(incoming.Key)).SetTurnID(turn).Exec(ctx); err != nil {
					return err
				}
				if err := addRunInput(ctx, tx, incoming, turn, false); err != nil {
					return err
				}
				channelInputs = true
			}
			if channelInputs {
				return insertEvent(ctx, s.DB, tx, c.ID, turn, "message", "")
			}
			return nil
		})
		if err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrConfirmation) &&
			!errors.Is(err, ErrTokenQuota) && !errors.Is(err, relay.ErrModel) {
			return err
		}
	}
	return nil
}

func withoutResidentSubmission() predicate.ResidentEvent {
	return func(selector *entsql.Selector) {
		item := entsql.Table(submission.Table)
		submitted := entsql.Dialect(selector.Dialect()).Select(item.C(submission.FieldID)).From(item).
			Where(entsql.ColumnsEQ(item.C(submission.FieldKey), selector.C(residentevent.FieldMessageID)))
		selector.Where(entsql.NotExists(submitted))
	}
}

func (r *ResidentRuntime) SendChannel(ctx context.Context, account, owner, text, request, binding, reply string, version []byte, files []MessageAttachment, source *wire.InboundSource, metadata *wire.InboundMetadata) (string, error) {
	return r.service.SendChannel(ctx, account, owner, text, request, binding, reply, version, files, source, metadata)
}
