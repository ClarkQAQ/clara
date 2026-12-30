package conversation

import (
	"context"
	"encoding/json"
	"errors"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	runevents "clara/internal/agent/events"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	"clara/internal/logging"
	"clara/internal/relay"
	store "clara/internal/store/cloud"
	"clara/pkg/util/id"
	entsql "entgo.io/ent/dialect/sql"
)

// DefaultPersonalAgentName is the initial name of an account's personal Agent.
const DefaultPersonalAgentName = "Clara"

const PersonalAgentNameChangedEvent = "profile.name_changed"

type PersonalAgentNameChange struct {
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
	body, err := json.Marshal(PersonalAgentNameChange{PreviousName: previousName, Name: conversation.Title})
	if err != nil {
		return err
	}
	if err := tx.ResidentEvent.Create().SetKey(id.New("event")).SetAgentID(agentID).SetRunID("").
		SetKind(PersonalAgentNameChangedEvent).SetBody(string(body)).SetCreatedAt(host.Now()).Exec(ctx); err != nil {
		return err
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			s.Signal()
			return nil
		})
	})
	return nil
}

func (r *Service) Ensure(ctx context.Context, account string) (*ent.Conversation, error) {
	return r.Create(ctx, account, "", true)
}

var ErrMessageNotSent = errors.New("reply was not sent with clara__message__send. Retry or check the model's tool support")

// Enqueue delivers an event to the personal Agent's conversation runtime.
func (r *Service) Enqueue(ctx context.Context, account, owner, kind, body, key string) (string, error) {
	if kind != "automation" && kind != "tick" {
		return "", host.ErrInvalid
	}
	if key == "" {
		key = id.New("event")
	}
	var run string
	err := r.DB.Write(ctx, func(tx *ent.Tx) error {
		var err error
		run, err = r.EnqueueResident(ctx, tx, account, owner, kind, body, key)
		return err
	})
	if err == nil {
		r.Log.DebugContext(logging.WithRunID(ctx, run), "resident event accepted", "conversation_id", owner, "kind", kind)
		r.Signal()
	}
	return run, err
}

func (r *Service) EnqueueResident(ctx context.Context, tx *ent.Tx, account, owner, kind, body, key string) (string, error) {
	if _, err := r.DB.LockAccount(ctx, tx, account); err != nil {
		return "", err
	}
	c, err := runevents.LockOwnedConversation(ctx, r.DB, tx, account, owner)
	if err != nil {
		return "", err
	}
	if c.Kind != "clara" {
		return "", host.ErrInvalid
	}
	eventID := id.Derive("event", "resident", owner+":"+kind+":"+key)
	existing, err := tx.ResidentEvent.Query().Where(residentevent.KeyEQ(eventID)).Only(ctx)
	if err == nil {
		if existing.Body != body {
			return "", host.ErrInvalid
		}
		return existing.RunID, nil
	}
	if !ent.IsNotFound(err) {
		return "", err
	}
	if err := r.canSubmit(ctx, tx, c); err != nil {
		return "", err
	}
	rewriting, err := runevents.ContextOperationRunning(ctx, tx.Client(), owner)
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
		SetKind(kind).SetBody(body).SetCreatedAt(host.Now()).Exec(ctx)
	return run, err
}

func (r *Service) eventRun(ctx context.Context, tx *ent.Tx, c *ent.Conversation) (string, error) {
	active, err := tx.Run.Query().Where(run.ConversationIDEQ(c.ID), runevents.DispatchableRunState()).
		Select(run.FieldID, run.FieldBackgroundTick).Only(ctx)
	if err == nil {
		if active.BackgroundTick {
			return "", nil
		}
		return active.ID, nil
	}
	if !ent.IsNotFound(err) {
		return "", err
	}
	s := r
	if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
		active, err := runevents.ActiveRunCount(ctx, tx.Client(), c.AccountID)
		if err != nil {
			return "", err
		}
		if active >= limit {
			return "", host.ErrBusy
		}
	}
	alias := c.ModelAlias
	if s.SelectModel != nil {
		alias, err = s.SelectModel(ctx, tx, c.AccountID, c.ModelAlias, c.ReasoningEffort)
		if err != nil {
			return "", err
		}
	}
	turn := id.New("resident_run")
	_, err = s.createQueuedRun(ctx, tx, c, turn, alias, c.ReasoningEffort, false)
	if err == nil {
		s.DB.NotifyAccountActivityAfterCommit(tx, c.AccountID)
	}
	return turn, err
}

func residentIdentity(ctx context.Context, client *ent.Client, conversation string) (int64, error) {
	return client.ResidentAgent.Query().Where(residentagent.ConversationIDEQ(conversation)).OnlyID(ctx)
}

func addRunInput(ctx context.Context, tx *ent.Tx, input *ent.Message, turn string) error {
	if err := tx.TurnInput.Create().SetTurnID(turn).SetMessageID(input.ID).Exec(ctx); err != nil {
		return err
	}
	current, err := tx.Run.Get(ctx, turn)
	if err == nil && current.WakeAt != 0 {
		return tx.Run.UpdateOneID(turn).SetWakeAt(0).Exec(ctx)
	}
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

func (r *Service) PromoteEvents(ctx context.Context, filter ...predicate.ResidentAgent) error {
	s := r
	eligible := []predicate.ResidentEvent{residentevent.RunIDEQ(""), residentevent.DeliveredEQ(false),
		residentevent.Or(residentevent.MessageIDEQ(""), residentevent.And(residentevent.KindEQ("channel"), WithoutResidentSubmission()))}
	rows, err := s.DB.ResidentAgent.Query().Where(filter...).Where(residentagent.PausedEQ(false), residentagent.HasResidentEventsWith(eligible...),
		residentagent.HasConversationWith(conv.PausedEQ(false), conv.QueuePausedEQ(false),
			conv.Not(conv.HasRunsWith(run.StateEQ(run.StateStopping))),
			conv.Not(conv.HasContextOperationsWith(runevents.ActiveContextOperationState())))).
		All(store.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	for _, owner := range rows {
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, owner.AccountID); err != nil {
				return ent.MaskNotFound(err)
			}
			c, err := runevents.LockOwnedConversation(ctx, s.DB, tx, owner.AccountID, owner.ConversationID)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			if c.Paused || c.QueuePaused {
				return nil
			}
			if err := runevents.EnsureNotStopping(ctx, tx, c.ID); err != nil {
				return err
			}
			rewriting, err := runevents.ContextOperationRunning(ctx, tx.Client(), c.ID)
			if err != nil || rewriting {
				return err
			}
			pending, err := tx.ResidentEvent.Query().Where(eligible...).Where(residentevent.AgentIDEQ(owner.ID)).
				Order(ent.Asc(residentevent.FieldID)).All(ctx)
			if err != nil || len(pending) == 0 {
				return err
			}
			if err := s.canSubmit(ctx, tx, c); err != nil {
				return err
			}
			turn, err := r.eventRun(ctx, tx, c)
			if err != nil || turn == "" {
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
				incoming, err := chatlog.ReplyMessage(ctx, tx.Client(), c.ID, item.MessageID)
				if err != nil {
					return err
				}
				if err := tx.Message.Update().Where(chatlog.MessageBatchRows(incoming.Key)).SetTurnID(turn).Exec(ctx); err != nil {
					return err
				}
				if err := addRunInput(ctx, tx, incoming, turn); err != nil {
					return err
				}
				channelInputs = true
			}
			if channelInputs {
				return runevents.InsertEvent(ctx, s.DB, tx, c.ID, turn, "message", "")
			}
			return nil
		})
		if err != nil && !errors.Is(err, host.ErrBusy) && !errors.Is(err, host.ErrConfirmation) &&
			!errors.Is(err, host.ErrPersonalAgent) && !errors.Is(err, relay.ErrModel) {
			return err
		}
	}
	return nil
}

func WithoutResidentSubmission() predicate.ResidentEvent {
	return func(selector *entsql.Selector) {
		item := entsql.Table(submission.Table)
		submitted := entsql.Dialect(selector.Dialect()).Select(item.C(submission.FieldID)).From(item).
			Where(entsql.ColumnsEQ(item.C(submission.FieldKey), selector.C(residentevent.FieldMessageID)))
		selector.Where(entsql.NotExists(submitted))
	}
}
