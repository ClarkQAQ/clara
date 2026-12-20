package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"clara/internal/blob"
	"clara/internal/composer"
	"clara/internal/db/ent"
	conv "clara/internal/db/ent/conversation"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/internal/db/entstore"
	"clara/internal/id"
)

type EditableTurnInput struct {
	TurnID, MessageID, Draft   string
	HasAttachments, Correction bool
	ComposerContent            *composer.Content
}

type TurnInputEdit struct {
	MessageID, Text, RequestID string
	ComposerContent            *composer.Content `json:",omitempty"`
}

type editableInput struct {
	retryTarget
	draft   string
	files   []MessageAttachment
	receipt *ent.Submission
}

func latestOrdinaryRecoveryRun(ctx context.Context, client *ent.Client, conversation string) (*ent.Run, error) {
	return client.Run.Query().Where(run.ConversationIDEQ(conversation), run.KindEQ(run.KindOrdinary), run.BackgroundTickEQ(false)).
		Order(ent.Desc(run.FieldSequence)).First(ctx)
}

func pendingTurnEditExists(ctx context.Context, client *ent.Client, conversation string) (bool, error) {
	return client.Submission.Query().Where(submission.ConversationIDEQ(conversation), submission.StatusEQ(submission.StatusPendingEdit)).Exist(ctx)
}

func latestEditableInput(ctx context.Context, client *ent.Client, chat *ent.Conversation) (*editableInput, error) {
	current, err := latestOrdinaryRecoveryRun(ctx, client, chat.ID)
	if err != nil {
		return nil, ent.MaskNotFound(err)
	}
	switch current.State {
	case run.StateQueued, run.StateRunning, run.StateStopping, run.StateCompleted, run.StateFailed, run.StateStopped, run.StateInterrupted:
	default:
		return nil, nil
	}
	target, err := retryRunTarget(ctx, client, current)
	if err != nil || len(target.input) != 1 {
		return nil, err
	}
	input := target.input[0]
	if input.Role != "user" || input.ChannelID != "web" || isApprovalMessage(chat.ID, input.Key, input.ReplyTo) {
		return nil, nil
	}
	later, err := laterRecoveryMessages(ctx, client, current, target.input)
	if err != nil || later {
		return nil, err
	}
	files, err := messageBatchFiles(ctx, client, chat.ID, input)
	if err != nil {
		return nil, err
	}
	receipt, err := client.Submission.Query().Where(submission.ConversationIDEQ(chat.ID), submission.KeyEQ(input.Key)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	draft := VisibleMessageText(input)
	if receipt != nil {
		draft = receipt.Draft
	}
	return &editableInput{retryTarget: target, draft: draft, files: files[input.Key], receipt: receipt}, nil
}

func editedInputBody(input *editableInput, draft string) (string, error) {
	body := draft
	if item := input.receipt; item != nil && len(item.Skills) != 0 {
		var skills []ComposerSkill
		if err := json.Unmarshal(item.Skills, &skills); err != nil {
			return "", err
		}
		if len(skills) != 0 {
			// Preserve skill instructions that the composer put before the draft.
			prefix := item.Body
			if previous := strings.TrimSpace(item.Draft); previous != "" {
				var found bool
				prefix, found = strings.CutSuffix(item.Body, "\n\n"+previous)
				if !found {
					prefix = ""
				}
			}
			if prefix != "" {
				body = strings.TrimSpace(prefix + "\n\n" + draft)
			}
		}
	}
	if body == "" && len(input.files) == 0 {
		return "", ErrInvalid
	}
	return body, nil
}

func (s *Service) editLatestTurn(ctx context.Context, account, conversation, turnID string, selection *ModelSelection, edit TurnInputEdit) (string, error) {
	var composed composedInput
	if edit.ComposerContent != nil {
		composed = composeInput(edit.ComposerContent)
		edit.Text = composed.draft
	} else {
		edit.Text = strings.TrimSpace(edit.Text)
	}
	if err := checkInputBytes(len(edit.Text), s.Blobs.Limits().MessageBytes, "message"); err != nil {
		return "", err
	}
	if edit.MessageID == "" || len(edit.RequestID) > 100 {
		return "", ErrInvalid
	}
	key := id.New("msg")
	if edit.RequestID != "" {
		key = id.Derive("msg", "edit-turn-input", conversation+"\x00"+edit.RequestID)
	}
	payload, err := json.Marshal(struct {
		Turn      string
		Edit      TurnInputEdit
		Selection *ModelSelection
	}{turnID, edit, selection})
	if err != nil {
		return "", err
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(payload))
	var replacement string
	var stopping job
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		chat, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if chat.Kind != conv.KindOrdinary {
			return ErrNotOrdinary
		}
		if chat.Archived {
			return ErrArchived
		}
		if chat.Paused {
			return ErrBusy
		}
		prior, err := tx.Submission.Query().Where(submission.KeyEQ(key), submission.ConversationIDEQ(conversation)).Only(ctx)
		if err == nil {
			if prior.Fingerprint != fingerprint || prior.EditSourceTurnID != turnID {
				return ErrInvalid
			}
			replacement = prior.EditResultTurnID
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		input, err := latestEditableInput(ctx, tx.Client(), chat)
		if err != nil {
			return err
		}
		if input == nil || input.run.ID != turnID || input.input[0].Key != edit.MessageID {
			return ErrStaleRetry
		}
		if _, err := readProject(ctx, tx.Client(), account, chat.GroupID); err != nil {
			return err
		}
		if err := s.canSubmit(ctx, tx, chat); err != nil && !errors.Is(err, ErrConfirmation) {
			return err
		}
		model, err := s.retryModel(ctx, tx, chat, selection)
		if err != nil {
			return err
		}
		files, err := json.Marshal(input.files)
		if err != nil {
			return err
		}
		original := input.input[0]
		create := tx.Submission.Create().SetKey(key).SetConversationID(conversation).SetEditSourceTurnID(turnID).
			SetRole("user").SetDraft(edit.Text).SetReplyTo(original.Key).SetAttachments(files).
			SetKnowledgeContext(original.KnowledgeContext).
			SetMode(submission.ModeSteer).SetStatus(submission.StatusPendingEdit).SetFingerprint(fingerprint).
			SetModelAlias(model.Alias).SetReasoningEffort(model.Effort).SetRuntimeMode(model.RuntimeMode).SetPlanMode(chat.PlanMode).SetCreatedAt(now())
		if edit.ComposerContent != nil {
			if err := s.validateComposerReferences(ctx, tx.Client(), chat, edit.ComposerContent); err != nil {
				return err
			}
			if !validSubmissionContent(composed.body, composed.skills, len(input.files) != 0) {
				return ErrInvalid
			}
			if err := s.ValidateKnowledgeReferences(ctx, tx.Client(), account, composed.references); err != nil {
				return err
			}
			skills, _ := json.Marshal(composed.skills)
			create.SetBody(composed.body).SetComposerContent(edit.ComposerContent).SetSkills(skills).
				SetKnowledgeReferences(encodeKnowledgeReferences(composed.references))
		} else {
			body, err := editedInputBody(input, edit.Text)
			if err != nil {
				return err
			}
			create.SetBody(body).SetKnowledgeReferences(original.KnowledgeReferences)
			if input.receipt != nil {
				create.SetSkills(input.receipt.Skills)
			}
		}
		pending, err := create.Save(ctx)
		if err != nil {
			return err
		}
		current := input.run
		j := job{turn: turnID, conversation: conversation, account: account, kind: string(current.Kind), planID: current.PlanID}
		switch current.State {
		case run.StateQueued:
			err = s.stopQueuedTurn(ctx, tx, j)
		case run.StateRunning, run.StateStopping:
			stopping = j
			err = s.beginTurnStop(ctx, tx, j, current.State)
		}
		if err != nil {
			return err
		}
		if (current.State == run.StateQueued || current.State == run.StateRunning) && !chat.QueuePaused {
			if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(false).Exec(ctx); err != nil {
				return err
			}
		}
		if stopping.turn == "" {
			replacement, err = s.applyPendingTurnEdit(ctx, tx, chat, pending)
			if err != nil {
				return err
			}
		}
		if replacement == "" {
			return queueChanged(ctx, s.DB, tx, conversation)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if stopping.turn != "" {
		s.cancelStoppingTurn(stopping)
	}
	s.signal()
	return replacement, nil
}

// Apply accepted edits before considering unrelated submissions in the queue.
func (s *Service) applyPendingTurnEdits(ctx context.Context) error {
	rows, err := s.DB.Submission.Query().Where(submission.StatusEQ(submission.StatusPendingEdit),
		submission.HasConversationWith(conv.ArchivedEQ(false), conv.LockedEQ(false), conv.PausedEQ(false),
			conv.Not(conv.HasRunsWith(run.Or(activeRunState(), unconfirmedRun()))), conv.Not(conv.HasContextOperationsWith(activeContextOperationState())))).
		WithConversation().Order(ent.Asc(submission.FieldID)).All(entstore.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Edges.Conversation == nil {
			continue
		}
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			account := row.Edges.Conversation.AccountID
			if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
				return ent.MaskNotFound(err)
			}
			chat, err := lockOwnedConversation(ctx, s.DB, tx, account, row.ConversationID)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			if chat.Archived || chat.Locked || chat.Paused {
				return nil
			}
			pending, err := tx.Submission.Query().Where(submission.IDEQ(row.ID), submission.StatusEQ(submission.StatusPendingEdit)).Only(ctx)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			_, err = s.applyPendingTurnEdit(ctx, tx, chat, pending)
			return err
		})
		if err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "pending input edit failed", "conversation_id", row.ConversationID, "error_type", fmt.Sprintf("%T", err))
		}
	}
	return ctx.Err()
}

// Eligibility after acceptance is determined from the settled run. Messages admitted
// to the queue after the reservation wait for the edit to be applied.
func (s *Service) applyPendingTurnEdit(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, pending *ent.Submission) (string, error) {
	active, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID), activeRunState()).Exist(ctx)
	if err != nil || active {
		return "", err
	}
	rewriting, err := contextOperationRunning(ctx, tx.Client(), chat.ID)
	if err != nil || rewriting {
		return "", err
	}
	if chat.GroupID != "" {
		if _, err := readProject(ctx, tx.Client(), chat.AccountID, chat.GroupID); err != nil {
			if errors.Is(err, blob.ErrProjectFolderRequired) {
				return "", nil
			}
			return "", err
		}
	}
	if err := s.canSubmit(ctx, tx, chat); err != nil {
		if errors.Is(err, ErrConfirmation) {
			return "", nil
		}
		return "", err
	}
	if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
		count, err := activeRunCount(ctx, tx.Client(), chat.AccountID)
		if err != nil || count >= limit {
			return "", err
		}
	}
	current, err := tx.Run.Query().Where(run.IDEQ(pending.EditSourceTurnID), run.ConversationIDEQ(chat.ID)).Only(ctx)
	if err != nil {
		return "", err
	}
	correction, err := hasRecoveryBoundary(ctx, tx.Client(), current)
	if err != nil {
		return "", err
	}
	if correction || current.State == run.StateInterrupted {
		if err := tx.Submission.UpdateOneID(pending.ID).SetStatus(submission.StatusQueued).Exec(ctx); err != nil {
			return "", err
		}
		if err := s.attachSubmission(ctx, tx, chat, pending.Key, "", ""); err != nil {
			return "", err
		}
		attached, err := tx.Submission.Get(ctx, pending.ID)
		if err != nil {
			return "", err
		}
		if err := tx.Submission.UpdateOneID(pending.ID).SetEditResultTurnID(attached.TurnID).Exec(ctx); err != nil {
			return "", err
		}
		return attached.TurnID, queueChanged(ctx, s.DB, tx, chat.ID)
	}
	target, err := retryRunTarget(ctx, tx.Client(), current)
	if err != nil {
		return "", err
	}
	if len(target.input) != 1 || target.input[0].Key != pending.ReplyTo {
		return "", ErrStaleRetry
	}
	selection := ModelSelection{Alias: pending.ModelAlias, Effort: pending.ReasoningEffort, RuntimeMode: pending.RuntimeMode}
	replacement, err := s.replaceReply(ctx, tx, chat, target, selection, pending.PlanMode)
	if err != nil {
		return "", err
	}
	if err := tx.Message.UpdateOneID(target.input[0].ID).SetBody(pending.Body).SetComposerContent(pending.ComposerContent).
		SetKnowledgeReferences(pending.KnowledgeReferences).Exec(ctx); err != nil {
		return "", err
	}
	if err := tx.Submission.Update().Where(submission.ConversationIDEQ(chat.ID), submission.KeyEQ(pending.ReplyTo)).
		SetBody(pending.Body).SetDraft(pending.Draft).SetComposerContent(pending.ComposerContent).
		SetSkills(pending.Skills).SetKnowledgeReferences(pending.KnowledgeReferences).Exec(ctx); err != nil {
		return "", err
	}
	return replacement, tx.Submission.UpdateOneID(pending.ID).SetStatus(submission.StatusAppliedEdit).SetEditResultTurnID(replacement).Exec(ctx)
}
