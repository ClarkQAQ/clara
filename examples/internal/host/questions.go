package host

import (
	"context"
	"errors"
	"sync"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type questionQueue struct {
	mu      sync.Mutex
	pending []*tool.QuestionBatch
}

// Script receipts contain both the question and its ID. Never replay a call.
func (q *questionQueue) restore(history []model.Message) {
	answered := map[string]bool{}
	for _, msg := range history {
		if msg.Metadata != nil && msg.Metadata.QuestionID != "" {
			answered[msg.Metadata.QuestionID] = true
		}
	}
	for _, msg := range history {
		if msg.Role == model.MessageRoleTool {
			if batch := tool.CollectQuestions([]model.Message{msg}); batch != nil && !answered[batch.ID] {
				q.pending = append(q.pending, batch)
			}
		}
	}
}

func (h *Conversation) postQuestions(step core.StepResult) error {
	batch := tool.CollectQuestions(step.Messages)
	if batch == nil {
		return nil
	}
	h.questions.mu.Lock()
	defer h.questions.mu.Unlock()
	h.questions.pending = append(h.questions.pending, batch)
	return h.Session.Emit(context.Background(), "input.requested", batch.Questions)
}

// Answer submits the oldest group as a single new user message.
func (h *Conversation) Answer(ctx context.Context, mode prompt.Mode, answers map[string]string) (*core.Run, error) {
	q := &h.questions
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return nil, errors.New("no pending questions")
	}
	batch := q.pending[0]
	replies := batch.Replies(answers)
	if len(replies) != len(answers) {
		return nil, errors.New("invalid question answers")
	}
	active := h.Session.Active()
	if len(replies) > 0 {
		if active != nil && batch.Sync {
			q.mu.Unlock()
			_, err := active.Wait(ctx)
			q.mu.Lock()
			if err != nil {
				return nil, err
			}
			if len(q.pending) == 0 || q.pending[0] != batch {
				return nil, errors.New("question group already answered")
			}
			active = nil
		}
		msg := batch.Answer(answers)
		if active != nil {
			if err := active.Steer(msg); err != nil {
				return nil, err
			}
		} else {
			call := h.Call(mode)
			call.Messages = []model.Message{msg}
			var err error
			active, err = h.Session.Start(ctx, call)
			if err != nil {
				return nil, err
			}
		}
	}
	q.pending = q.pending[1:]
	return active, h.Session.Emit(ctx, "input.answered", replies)
}
