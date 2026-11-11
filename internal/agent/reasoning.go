package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"clara-cloud/internal/db/query"
	"clara-cloud/internal/relay"
)

const reasoningPreviewInterval = 120 * time.Millisecond

func remainingReasoningBytes(ctx context.Context, reader query.DBTX, turn string) (int, error) {
	used, err := query.New(reader).AgentReasoningBytes(ctx, turn)
	return max(0, (16<<10)-int(used)), err
}

func clearReasoningPreview(ctx context.Context, connection query.DBTX, turn string) error {
	return query.New(connection).ClearAgentReasoningPreview(ctx, turn)
}

func (s *Service) watchReasoningPreview(ctx context.Context, j job, capture *relay.ReasoningCapture) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.publishReasoningPreviews(ctx, j, capture.Updates()); err != nil && ctx.Err() == nil {
			s.Log.Warn("reasoning preview failed", "turn", j.turn, "error_type", fmt.Sprintf("%T", err))
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s *Service) publishReasoningPreviews(ctx context.Context, j job, updates <-chan relay.ReasoningPreview) error {
	timer := time.NewTimer(reasoningPreviewInterval)
	timer.Stop()
	defer timer.Stop()
	var timerC <-chan time.Time
	var pending, sent relay.ReasoningPreview
	var last time.Time
	remaining := -1
	for {
		select {
		case <-ctx.Done():
			return nil
		case pending = <-updates:
			if wait := time.Until(last.Add(reasoningPreviewInterval)); wait > 0 && pending.Active == sent.Active {
				timer.Reset(wait)
				timerC = timer.C
				continue
			}
		case <-timerC:
		}
		timer.Stop()
		timerC = nil
		if remaining < 0 {
			var err error
			remaining, err = remainingReasoningBytes(ctx, s.DB, j.turn)
			if err != nil || remaining == 0 {
				return err
			}
		}
		pending.Text, _ = clipActivity(pending.Text, remaining)
		if pending == sent || pending.Text == "" {
			continue
		}
		body, err := json.Marshal(pending)
		if err != nil {
			return err
		}
		if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
			if err := clearReasoningPreview(ctx, tx, j.turn); err != nil {
				return err
			}
			return query.New(tx).InsertAgentReasoningPreview(ctx, query.InsertAgentReasoningPreviewParams{Body: string(body), CreatedAt: now(), ID: j.turn})
		}); err != nil {
			return err
		}
		sent, last = pending, time.Now()
	}
}
