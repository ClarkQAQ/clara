package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	"clara/internal/relay"
)

const reasoningPreviewInterval = 120 * time.Millisecond

func clearReasoningPreview(ctx context.Context, client *ent.Client, turn string) error {
	_, err := client.Event.Delete().Where(event.TurnIDEQ(turn), event.KindEQ("reasoning.preview")).Exec(ctx)
	return err
}

func (s *Service) watchReasoningPreview(ctx context.Context, j job, capture *relay.ReasoningCapture) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.publishReasoningPreviews(ctx, j, capture.Updates()); err != nil && ctx.Err() == nil {
			s.Log.WarnContext(ctx, "reasoning preview failed", "error_type", fmt.Sprintf("%T", err))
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
		if pending == sent || pending.Text == "" {
			continue
		}
		body, err := json.Marshal(pending)
		if err != nil {
			return err
		}
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockConversation(ctx, tx, j.conversation); err != nil {
				if ent.IsNotFound(err) {
					return nil
				}
				return err
			}
			if err := clearReasoningPreview(ctx, tx.Client(), j.turn); err != nil {
				return err
			}
			_, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation), run.StateEQ(run.StateRunning)).OnlyID(ctx)
			if ent.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			_, err = s.DB.AppendTimeline(ctx, tx, entstore.TimelineEvent{
				ConversationID: j.conversation, TurnID: j.turn,
				Kind: "reasoning.preview", Body: string(body), CreatedAt: now(),
			})
			return err
		}); err != nil {
			return err
		}
		sent, last = pending, time.Now()
	}
}
