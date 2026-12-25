package code

import (
	"maps"
	"slices"

	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

type PendingQuestion struct {
	tool.QuestionBatch
	PlanID string `json:",omitempty"`
}

func (s *Store) PendingQuestions() []PendingQuestion {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.data.Questions)
}

func (s *Store) QuestionHistory(batch tool.QuestionBatch) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	batch.Questions = slices.Clone(batch.Questions)
	for i, q := range batch.Questions {
		if s.data.SkippedQuestions[q.ItemID] {
			batch.Questions[i].Text = "Skipped · " + q.Text
		}
	}
	return batch.Display()
}

func (d *sessionData) resolveQuestion(key string, replies tool.QuestionReplies) error {
	for i, q := range d.Questions {
		if q.ID != key {
			continue
		}
		if len(replies) < len(q.Questions) {
			skipped := make(map[string]bool)
			maps.Copy(skipped, d.SkippedQuestions)
			for _, item := range q.Questions {
				skipped[item.ItemID] = true
			}
			for _, reply := range replies {
				delete(skipped, reply.QuestionItemID)
			}
			d.SkippedQuestions = skipped
		}
		d.Questions = slices.Delete(slices.Clone(d.Questions), i, i+1)
		return nil
	}
	return errs.ErrConflict
}

func (s *Store) SkipQuestions(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if err := next.resolveQuestion(key, nil); err != nil {
		return err
	}
	return s.commit(next)
}

// Resolve the group in the same checkpoint that accepts its reply.
func (d *sessionData) inputText(input model.Message) (string, error) {
	text := Text(input)
	if input.Metadata == nil || input.Metadata.QuestionID == "" {
		return text, nil
	}
	replies := tool.ParseQuestionReplies(text)
	if len(replies) == 0 {
		return "", errs.New(errs.CodeInvalidArgument, "invalid question response")
	}
	if err := d.resolveQuestion(input.Metadata.QuestionID, replies); err != nil {
		return "", err
	}
	return replies.Display(), nil
}

func questionCounts(questions []PendingQuestion) *appwire.QuestionCounts {
	counts := new(appwire.QuestionCounts)
	for _, q := range questions {
		if q.Sync {
			counts.Blocking++
		} else {
			counts.Async++
		}
	}
	return counts
}

func (m Meta) Pending() appwire.PendingSummary {
	return appwire.PendingSummary{Plan: m.PendingPlan != nil, Questions: m.Questions}
}
