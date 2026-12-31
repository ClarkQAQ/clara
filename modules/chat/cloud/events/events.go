package events

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/ent/cloud/contextoperation"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
	"clara/pkg/tool/subagent"
	entsql "entgo.io/ent/dialect/sql"
)

func OwnedConversation(ctx context.Context, client *ent.Client, account, conversation string) (*ent.Conversation, error) {
	return client.Conversation.Query().Where(conv.AccountIDEQ(account), conv.IDEQ(conversation)).Only(ctx)
}

type composerSettings struct {
	DefaultPlanMode           bool `json:"defaultPlanMode"`
	DisablePlanModeOnApproval bool `json:"disablePlanModeOnApproval"`
	PromptSuggestions         bool `json:"promptSuggestions"`
}

func ReadComposerSettings(ctx context.Context, client *ent.Client, account string) (composerSettings, error) {
	settings := composerSettings{DefaultPlanMode: true, DisablePlanModeOnApproval: true, PromptSuggestions: true}
	row, err := client.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Select(accountpreference.FieldComposer).Only(ctx)
	if ent.IsNotFound(err) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if len(row.Composer) != 0 {
		err = json.Unmarshal(row.Composer, &settings)
	}
	return settings, err
}

func ConversationBusy() predicate.Conversation {
	return conv.Or(
		conv.HasRunsWith(ActiveRunState()),
		conv.HasContextOperationsWith(ActiveContextOperationState()),
		conv.HasSubmissionsWith(submission.StatusEQ(submission.StatusPendingEdit)),
	)
}

func EnsureIdle(ctx context.Context, tx *ent.Tx, conversation string) error {
	exists, err := tx.Conversation.Query().Where(conv.IDEQ(conversation), ConversationBusy()).Exist(ctx)
	if err == nil && exists {
		return host.ErrBusy
	}
	return err
}

func InsertEvent(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, kind, body string) error {
	if kind == "team" {
		var record subagent.Event
		if json.Unmarshal([]byte(body), &record) == nil && record.At != 0 {
			if err := tx.Event.Create().SetConversationID(conversation).SetTurnID(turn).SetTaskID(record.ID).
				SetKind("team.detail").SetBody(body).SetCreatedAt(record.At).Exec(ctx); err != nil {
				return err
			}
			account, err := tx.Conversation.Query().Where(conv.IDEQ(conversation)).Select(conv.FieldAccountID).String(ctx)
			if err != nil {
				return err
			}
			db.NotifyPageAfterCommit(tx, account, "tasks:"+record.ID)
			summary, visible := record.Summary()
			if !visible {
				return nil
			}
			body = host.PromptJSON(summary)
		}
	}
	_, err := db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: conversation, TurnID: turn, Kind: kind, Body: body, CreatedAt: host.Now(),
	})
	return err
}

func (s *Service) Emit(ctx context.Context, conversation, turn, kind, body string) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		return InsertEvent(ctx, s.DB, tx, conversation, turn, kind, body)
	})
}

func (s *Service) EmitRunning(ctx context.Context, j turnstate.Job, kind, body string) error {
	if j.Tick != nil {
		return ctx.Err()
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.Conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		states := run.StateEQ(run.StateRunning)
		if kind == "tool.output" {
			states = run.StateIn(run.StateRunning, run.StateStopping)
		}
		running, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation), states).Exist(ctx)
		if err != nil || !running {
			return err
		}
		return InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, kind, body)
	})
}

func ActiveRunState() predicate.Run {
	return run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)
}

func DispatchableRunState() predicate.Run {
	return run.StateIn(run.StateQueued, run.StateRunning)
}

func ActiveRunID(ctx context.Context, client *ent.Client, conversation string) (string, error) {
	return client.Run.Query().Where(run.ConversationIDEQ(conversation), DispatchableRunState()).OnlyID(ctx)
}

func IsBackgroundTickRun(ctx context.Context, client *ent.Client, turn string) (bool, error) {
	return client.Run.Query().Where(run.IDEQ(turn), run.BackgroundTickEQ(true)).Exist(ctx)
}

func ConversationStopping(ctx context.Context, tx *ent.Tx, conversation string) (bool, error) {
	return tx.Conversation.Query().Where(conv.IDEQ(conversation), conv.Or(
		conv.HasRunsWith(run.StateEQ(run.StateStopping)),
		conv.HasContextOperationsWith(contextoperation.StateEQ(contextoperation.StateStopping)),
	)).Exist(ctx)
}

func EnsureNotStopping(ctx context.Context, tx *ent.Tx, conversation string) error {
	stopping, err := ConversationStopping(ctx, tx, conversation)
	if err == nil && stopping {
		return host.ErrBusy
	}
	return err
}

func ActiveRunCount(ctx context.Context, client *ent.Client, account string) (int, error) {
	allowed, err := billing.PersonalAgentAccounts(ctx, client, host.Now())
	if err != nil {
		return 0, err
	}
	return client.Run.Query().Where(run.HasConversationWith(conv.AccountIDEQ(account), conv.Or(
		conv.KindEQ(conv.KindOrdinary), conv.HasAccountWith(allowed))), ActiveRunState(),
		run.Or(run.StateEQ(run.StateStopping), run.And(run.WakeAtLTE(host.Now()), run.WaitingDeviceIDEQ(""), WithoutSynchronousQuestion()))).Count(ctx)
}

func WithoutSynchronousQuestion() predicate.Run {
	return func(selector *entsql.Selector) {
		wait := entsql.Table(questionwait.Table)
		pending := entsql.Dialect(selector.Dialect()).Select(wait.C(questionwait.FieldID)).From(wait).
			Where(entsql.And(entsql.ColumnsEQ(wait.C(questionwait.FieldTurnID), selector.C(run.FieldID)),
				entsql.EQ(wait.C(questionwait.FieldAsynchronous), false), entsql.EQ(wait.C(questionwait.FieldDeadlineMs), 0), entsql.EQ(wait.C(questionwait.FieldResolvedAt), 0)))
		selector.Where(entsql.NotExists(pending))
	}
}

func UnconfirmedRun() predicate.Run {
	return run.And(run.StateEQ(run.StateInterrupted), run.AcknowledgedEQ(false))
}

func HasUnconfirmedRun(ctx context.Context, client *ent.Client, conversation string) (bool, error) {
	return client.Run.Query().Where(run.ConversationIDEQ(conversation), UnconfirmedRun()).Exist(ctx)
}

func NextRunSequence(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) (int64, error) {
	sequence := chat.ContextFloor
	latest, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID)).Order(ent.Desc(run.FieldSequence)).First(ctx)
	if err == nil {
		sequence = max(sequence, latest.Sequence)
	} else if !ent.IsNotFound(err) {
		return 0, err
	}
	return sequence + 1, nil
}
