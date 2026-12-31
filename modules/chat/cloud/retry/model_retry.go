package retry

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/models/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
)

const (
	Limit              = 3
	ModelRetryEvent    = "model.retry"
	ModelRetryEndEvent = "model.retry_end"
	ModelPartialEvent  = "model.partial"
)

type ModelRetryStatus struct {
	Attempt int    `json:"attempt,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	DelayMS int64  `json:"delay_ms,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Scope   string `json:"scope,omitempty"`
	ScopeID string `json:"scope_id,omitempty"`
}

func (s ModelRetryStatus) event() (string, string) {
	kind := ModelRetryEvent
	if s.Attempt == 0 {
		kind = ModelRetryEndEvent
	}
	body, _ := json.Marshal(s)
	return kind, string(body)
}

type Model struct {
	model.LanguageModel
	Start func(context.Context) (context.Context, error)
}

func (m Model) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	ctx, err := m.Start(ctx)
	if err != nil {
		return nil, err
	}
	return m.LanguageModel.Stream(ctx, call)
}

func (s *Service) StartAttempt(ctx context.Context, j turnstate.Job) error {
	if j.Tick != nil {
		return ctx.Err()
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.Conversation); err != nil {
			if ent.IsNotFound(err) {
				return context.Canceled
			}
			return err
		}
		running, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.StateEQ(run.StateRunning)).Exist(ctx)
		if err != nil {
			return err
		}
		if !running {
			return context.Canceled
		}
		if _, err := tx.Event.Delete().Where(event.TurnIDEQ(j.Turn), event.KindIn("text.delta", "reasoning.preview")).Exec(ctx); err != nil {
			return err
		}
		return runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "model.start", "")
	})
	if err != nil {
		return &host.CheckpointError{Cause: err}
	}
	return nil
}

func RetryStatus(attempt int, delay time.Duration, cause *core.ProviderError) ModelRetryStatus {
	reason := "upstream_connection_error"
	if cause != nil {
		if failure := relay.DiagnoseFailure(cause); failure.Code != "" {
			reason = failure.Code
		}
	}
	return ModelRetryStatus{Attempt: attempt, Limit: Limit, DelayMS: delay.Milliseconds(), Reason: reason}
}

func (s *Service) EmitModelRetry(ctx context.Context, j turnstate.Job, status ModelRetryStatus) {
	kind, body := status.event()
	if err := s.Events.EmitRunning(ctx, j, kind, body); err != nil && ctx.Err() == nil {
		s.Log.DebugContext(ctx, "could not publish model retry", "error_type", fmt.Sprintf("%T", err))
	}
}

func (s *Service) EmitCompactionRetry(ctx context.Context, conversation, operation string, attempt int, cause *core.ProviderError, delay time.Duration) {
	if operation == "" || ctx.Err() != nil {
		return
	}
	status := ModelRetryStatus{Scope: "compaction", ScopeID: operation}
	if attempt != 0 {
		status = RetryStatus(attempt, delay, cause)
		status.Scope, status.ScopeID = "compaction", operation
	}
	kind, body := status.event()
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, conversation); err != nil {
			return ent.MaskNotFound(err)
		}
		active, err := tx.ContextOperation.Query().Where(contextoperation.KeyEQ(operation),
			contextoperation.ConversationIDEQ(conversation), contextoperation.StateEQ(contextoperation.StateRunning)).Exist(ctx)
		if err != nil || !active {
			return err
		}
		return runevents.InsertEvent(ctx, s.DB, tx, conversation, operation, kind, body)
	}); err != nil && ctx.Err() == nil {
		s.Log.DebugContext(ctx, "could not publish compaction retry", "error_type", fmt.Sprintf("%T", err))
	}
}

func SaveFailedModelPreview(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job) error {
	timeline := tx.Event.Query().Where(event.TurnIDEQ(j.Turn))
	boundary, err := timeline.Clone().Where(event.KindIn("model.start", "model.end")).Order(ent.Desc(event.FieldID)).First(ctx)
	if err != nil {
		return ent.MaskNotFound(err)
	}
	if boundary.Kind != "model.start" {
		return nil
	}
	deltas, err := timeline.Where(event.KindEQ("text.delta"), event.IDGT(boundary.ID)).Order(ent.Asc(event.FieldID)).Select(event.FieldBody).Strings(ctx)
	if err != nil || len(deltas) == 0 {
		return err
	}
	return runevents.InsertEvent(ctx, db, tx, j.Conversation, j.Turn, ModelPartialEvent, strings.Join(deltas, ""))
}
