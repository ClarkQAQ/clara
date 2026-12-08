package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	"clara/internal/relay"
	"clara/pkg/core"
	"clara/pkg/model"
)

const (
	modelRetryLimit    = 3
	ModelRetryEvent    = "model.retry"
	ModelRetryEndEvent = "model.retry_end"
	ModelPartialEvent  = "model.partial"
)

type modelRetryStatus struct {
	Attempt int    `json:"attempt,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	DelayMS int64  `json:"delay_ms,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Scope   string `json:"scope,omitempty"`
	ScopeID string `json:"scope_id,omitempty"`
}

func (s modelRetryStatus) event() (string, string) {
	kind := ModelRetryEvent
	if s.Attempt == 0 {
		kind = ModelRetryEndEvent
	}
	body, _ := json.Marshal(s)
	return kind, string(body)
}

type runModel struct {
	model.LanguageModel
	start func(context.Context) (context.Context, error)
}

func (m runModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	ctx, err := m.start(ctx)
	if err != nil {
		return nil, err
	}
	return m.LanguageModel.Stream(ctx, call)
}

func (s *Service) startModelAttempt(ctx context.Context, j job) error {
	if j.tick != nil {
		return ctx.Err()
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.conversation); err != nil {
			if ent.IsNotFound(err) {
				return context.Canceled
			}
			return err
		}
		running, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.StateEQ(run.StateRunning)).Exist(ctx)
		if err != nil {
			return err
		}
		if !running {
			return context.Canceled
		}
		if _, err := tx.Event.Delete().Where(event.TurnIDEQ(j.turn), event.KindIn("text.delta", "reasoning.preview")).Exec(ctx); err != nil {
			return err
		}
		return insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "model.start", "")
	})
	if err != nil {
		return &checkpointError{cause: err}
	}
	return nil
}

func retryStatus(attempt int, delay time.Duration, cause *core.ProviderError) modelRetryStatus {
	reason := "upstream_connection_error"
	if cause != nil {
		if failure := relay.DiagnoseFailure(cause); failure.Code != "" {
			reason = failure.Code
		}
	}
	return modelRetryStatus{Attempt: attempt, Limit: modelRetryLimit, DelayMS: delay.Milliseconds(), Reason: reason}
}

func (s *Service) emitModelRetry(ctx context.Context, j job, status modelRetryStatus) {
	kind, body := status.event()
	if err := s.emitRunning(ctx, j, kind, body); err != nil && ctx.Err() == nil {
		s.Log.DebugContext(ctx, "could not publish model retry", "error_type", fmt.Sprintf("%T", err))
	}
}

func (s *Service) emitCompactionRetry(ctx context.Context, conversation, operation string, attempt int, cause *core.ProviderError, delay time.Duration) {
	if operation == "" || ctx.Err() != nil {
		return
	}
	status := modelRetryStatus{Scope: "compaction", ScopeID: operation}
	if attempt != 0 {
		status = retryStatus(attempt, delay, cause)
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
		return insertEvent(ctx, s.DB, tx, conversation, operation, kind, body)
	}); err != nil && ctx.Err() == nil {
		s.Log.DebugContext(ctx, "could not publish compaction retry", "error_type", fmt.Sprintf("%T", err))
	}
}

func saveFailedModelPreview(ctx context.Context, store *entstore.Store, tx *ent.Tx, j job) error {
	timeline := tx.Event.Query().Where(event.TurnIDEQ(j.turn))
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
	return insertEvent(ctx, store, tx, j.conversation, j.turn, ModelPartialEvent, strings.Join(deltas, ""))
}
