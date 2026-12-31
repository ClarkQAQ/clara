package conversation

import (
	"cmp"
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/submission"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
)

const ModelSelectionChanged = "model.selection"

type ModelChange struct {
	Previous  composer.ModelSelection
	Current   composer.ModelSelection
	Inherited bool `json:",omitempty"`
}

// Stored messages and timeline events retain their original JSON.
func NormalizeSelection(choice composer.ModelSelection) composer.ModelSelection {
	choice.RuntimeMode = core.NormalizeRuntime(choice.RuntimeMode)
	return choice
}

func conversationSelection(chat *ent.Conversation) composer.ModelSelection {
	return composer.ModelSelection{Alias: chat.ModelAlias, Effort: chat.ReasoningEffort, RuntimeMode: chat.RuntimeMode}
}

func saveSubmittedSelection(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, next composer.ModelSelection) error {
	if conversationSelection(chat) == next {
		return nil
	}
	return tx.Conversation.UpdateOneID(chat.ID).SetModelAlias(next.Alias).SetReasoningEffort(next.Effort).SetRuntimeMode(next.RuntimeMode).Exec(ctx)
}

func lastSentSelection(ctx context.Context, tx *ent.Tx, conversation string) (*composer.ModelSelection, error) {
	last, err := tx.Message.Query().Where(message.ConversationIDEQ(conversation), message.RoleEQ("user"), message.SendKeyEQ("")).
		Order(ent.Desc(message.FieldID)).Select(message.FieldModelSelection, message.FieldKey, message.FieldTurnID).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if last.ModelSelection != nil {
		return last.ModelSelection, nil
	}
	// Older messages kept the sent selection only on the submission or run.
	item, err := tx.Submission.Query().Where(submission.KeyEQ(last.Key)).
		Select(submission.FieldModelAlias, submission.FieldReasoningEffort, submission.FieldRuntimeMode).Only(ctx)
	if err == nil {
		return &composer.ModelSelection{Alias: item.ModelAlias, Effort: item.ReasoningEffort, RuntimeMode: item.RuntimeMode}, nil
	}
	if !ent.IsNotFound(err) {
		return nil, err
	}
	if last.TurnID == "" {
		return nil, nil
	}
	turn, err := tx.Run.Query().Where(run.IDEQ(last.TurnID)).Select(run.FieldModelAlias, run.FieldReasoningEffort, run.FieldRuntimeMode).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &composer.ModelSelection{Alias: turn.ModelAlias, Effort: turn.ReasoningEffort, RuntimeMode: turn.RuntimeMode}, nil
}

// Compare sent inputs in transcript order, including queued messages when they become visible.
func (s *Service) prepareUserMessage(ctx context.Context, tx *ent.Tx, create *ent.MessageCreate, conversation string, next composer.ModelSelection) error {
	create.SetModelSelection(&next)
	previous, err := lastSentSelection(ctx, tx, conversation)
	if err != nil || previous == nil {
		return err
	}
	prior := NormalizeSelection(*previous)
	if prior.Alias == next.Alias && cmp.Or(prior.RuntimeMode, prior.Effort) == cmp.Or(next.RuntimeMode, next.Effort) {
		return nil
	}
	sequence, err := chatlog.LatestMessageSequence(ctx, tx.Client(), conversation)
	if err != nil {
		return err
	}
	_, err = s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: conversation, Kind: ModelSelectionChanged, AfterMessageSequence: &sequence,
		Body: host.PromptJSON(ModelChange{Previous: prior, Current: next}), CreatedAt: host.Now(),
	})
	return err
}

// SentModelChanges also folds older picker events at one position into a single change.
func SentModelChanges(ctx context.Context, tx *ent.Tx, conversation string, preceding, through int64) ([]*ent.Event, error) {
	rows, err := tx.Event.Query().Where(event.ConversationIDEQ(conversation), event.KindEQ(ModelSelectionChanged),
		event.AfterMessageSequenceGTE(max(preceding, 1)), event.AfterMessageSequenceLT(through)).
		Order(ent.Asc(event.FieldAfterMessageSequence, event.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	changes := rows[:0]
	for i := 0; i < len(rows); {
		first := rows[i]
		i++
		for i < len(rows) && rows[i].AfterMessageSequence == first.AfterMessageSequence {
			i++
		}
		last := rows[i-1]
		if first != last {
			var start, end ModelChange
			if err := json.Unmarshal([]byte(first.Body), &start); err != nil {
				return nil, err
			}
			if err := json.Unmarshal([]byte(last.Body), &end); err != nil {
				return nil, err
			}
			end.Previous = NormalizeSelection(start.Previous)
			end.Current = NormalizeSelection(end.Current)
			if end.Previous == end.Current {
				continue
			}
			last.Body = host.PromptJSON(end)
		}
		changes = append(changes, last)
	}
	return changes, nil
}
