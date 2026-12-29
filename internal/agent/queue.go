package agent

import (
	"bytes"
	"clara/internal/apperror"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	ref "clara/ent/cloud/conversationfilereference"
	"clara/ent/cloud/conversationplan"
	"clara/ent/cloud/delegation"
	msg "clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/queueoperation"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	sub "clara/ent/cloud/submission"
	"clara/ent/cloud/turninput"
	"clara/internal/blob"
	"clara/internal/composer"
	"clara/internal/logging"
	"clara/internal/relay"
	store "clara/internal/store/cloud"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

var ErrQueueChanged = apperror.New("queue_changed", "The queue changed. Confirm it again.")
var ErrQueuePaused = apperror.New("queue_paused", "The queue is paused. Keep or clear it before sending.")

type ComposerSkill struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type Submission struct {
	Mode                string               `json:"mode"`
	Sequence            int64                `json:"sequence"`
	ID                  string               `json:"id"`
	Role                string               `json:"role"`
	SourceAgentID       string               `json:"source_agent_id,omitempty"`
	SourceName          string               `json:"source_name,omitempty"`
	Text                string               `json:"text"`
	ReplyTo             string               `json:"replyTo"`
	QuestionReplies     tool.QuestionReplies `json:"questionReplies,omitempty"`
	QuestionQuote       string               `json:"questionQuote,omitempty"`
	Attachments         []MessageAttachment  `json:"attachments"`
	Draft               string               `json:"draft"`
	ComposerContent     *composer.Content    `json:"composerContent,omitempty"`
	Skills              []ComposerSkill      `json:"skills"`
	KnowledgeReferences []KnowledgeReference `json:"knowledgeReferences,omitempty"`
	KnowledgeContext    *KnowledgeReference  `json:"knowledgeContext,omitempty"`
	CreatedAt           int64                `json:"createdAt"`
}

type Queue struct {
	Returned []string     `json:"returned,omitempty"`
	Messages []Submission `json:"messages"`
	Paused   bool         `json:"paused"`
	Version  int64        `json:"version"`
}

type SubmitInput struct {
	Text, ReplyTo, RequestID, Mode, QueueAction string
	QueueVersion                                int64
	Paths                                       []string
	Draft                                       *string
	ComposerContent                             *composer.Content `json:",omitempty"`
	Skills                                      []ComposerSkill
	KnowledgeReferences                         []KnowledgeReference `json:",omitempty"`
	KnowledgeContext                            *KnowledgeReference  `json:",omitempty"`
	Selection                                   *ModelSelection
	WithdrawnMessageID                          string `json:",omitempty"`
	questionQuote, questionTurnID               string
	questionReplies                             tool.QuestionReplies
}

type SubmissionResult struct {
	TurnID, MessageID, Status string
	dispatch                  *DispatchReceipt
}

func queuedSubmissions(conversation string) []predicate.Submission {
	return []predicate.Submission{sub.ConversationIDEQ(conversation), sub.StatusEQ(sub.StatusQueued)}
}

func (item *Submission) restoreComposerContent() {
	if item.ComposerContent == nil {
		item.ComposerContent = legacyComposerContent(item.Draft, item.Skills, item.KnowledgeReferences)
	}
}

func ReadQueue(ctx context.Context, tx *ent.Tx, conversation string) (Queue, error) {
	var result Queue
	chat, err := tx.Conversation.Get(ctx, conversation)
	if err != nil {
		return result, err
	}
	result.Paused, result.Version = chat.QueuePaused, chat.QueueVersion
	rows, err := tx.Submission.Query().Where(sub.ConversationIDEQ(conversation), sub.StatusIn(sub.StatusQueued, sub.StatusReturned)).Order(ent.Asc(sub.FieldID)).All(ctx)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		if row.Status == sub.StatusReturned {
			result.Returned = append(result.Returned, row.Key)
			continue
		}
		item, err := queueItem(row)
		if err != nil {
			return result, err
		}
		result.Messages = append(result.Messages, item)
	}
	return result, nil
}

func queueItem(row *ent.Submission) (Submission, error) {
	item := Submission{
		ID: row.Key, Sequence: row.ID, Mode: string(row.Mode), Role: row.Role, SourceAgentID: row.SourceAgentID, SourceName: row.SourceName, Text: row.Body,
		ReplyTo: row.ReplyTo, QuestionQuote: row.QuestionQuote, QuestionReplies: row.QuestionReplies, Draft: row.Draft, CreatedAt: row.CreatedAt,
	}
	if err := json.Unmarshal(row.Attachments, &item.Attachments); err != nil {
		return Submission{}, err
	}
	if err := json.Unmarshal(row.Skills, &item.Skills); err != nil {
		return Submission{}, err
	}
	var err error
	item.KnowledgeReferences, err = DecodeKnowledgeReferences(row.KnowledgeReferences)
	if err != nil {
		return Submission{}, err
	}
	item.ComposerContent = row.ComposerContent
	item.restoreComposerContent()
	item.KnowledgeContext, err = DecodeKnowledgeContext(row.KnowledgeContext)
	if err != nil {
		return Submission{}, err
	}
	if item.KnowledgeContext == nil {
		item.KnowledgeContext = &KnowledgeReference{}
	}
	return item, nil
}

func queueChanged(ctx context.Context, db *store.Store, tx *ent.Tx, conversation string) error {
	chat, err := tx.Conversation.UpdateOneID(conversation).AddQueueVersion(1).SetUpdatedAt(now()).Save(ctx)
	if err != nil {
		return err
	}
	if !chat.Temporary {
		db.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
	}
	return insertEvent(ctx, db, tx, conversation, "", "queue", "")
}

func (s *Service) MessageQueue(ctx context.Context, account, conversation string) (Queue, error) {
	var result Queue
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, err := ownedConversation(ctx, tx.Client(), account, conversation); err != nil {
			return err
		}
		var err error
		result, err = ReadQueue(ctx, tx, conversation)
		return err
	})
	return result, err
}

func (s *Service) Submit(ctx context.Context, account, conversation string, in SubmitInput) (SubmissionResult, error) {
	return s.submit(ctx, account, conversation, in, nil)
}

func (s *Service) submit(ctx context.Context, account, conversation string, in SubmitInput, source *dispatchSource) (SubmissionResult, error) {
	result, err := s.enqueue(ctx, account, conversation, in, source, nil)
	if err == nil {
		s.Log.DebugContext(logging.WithRunID(ctx, result.TurnID), "agent submission accepted", "conversation_id", conversation, "status", result.Status)
		s.signal()
	}
	return result, err
}

func (s *Service) enqueue(ctx context.Context, account, conversation string, in SubmitInput, source *dispatchSource, answerTx *ent.Tx) (SubmissionResult, error) {
	var result SubmissionResult
	if in.ComposerContent != nil {
		content := composeInput(in.ComposerContent)
		in.Text, in.Draft = content.body, &content.draft
		in.Skills, in.KnowledgeReferences = content.skills, content.references
	} else if answerTx == nil {
		if in.Draft == nil && in.Text != strings.TrimSpace(in.Text) {
			draft := in.Text
			in.Draft = &draft
		}
		in.Text = strings.TrimSpace(in.Text)
	}
	if in.Mode == "" {
		in.Mode = "steer"
	}
	if (in.Mode != "steer" && in.Mode != "queue") || (in.QueueAction != "" && in.QueueAction != "keep" && in.QueueAction != "clear") ||
		len(in.RequestID) > 100 {
		return result, ErrInvalid
	}
	if in.QueueAction != "" && in.Mode != "steer" {
		return result, ErrInvalid
	}
	if in.WithdrawnMessageID != "" && in.ReplyTo != "" {
		return result, ErrInvalid
	}
	if (len(in.KnowledgeReferences) > 0 || in.KnowledgeContext != nil) && source != nil {
		return result, ErrInvalid
	}
	if in.KnowledgeContext != nil && (in.KnowledgeContext.PageID != "") &&
		!knowledgeReferenceWellFormed(*in.KnowledgeContext) {
		return result, ErrInvalid
	}
	draft := in.Text
	if in.Draft != nil {
		draft = *in.Draft
	}
	// Generated skill instructions and the combined replies to already
	// validated questions are not part of a user's message budget.
	if answerTx == nil {
		size := len(draft)
		if in.ComposerContent == nil {
			size = max(size, len(in.Text))
		}
		if err := checkInputBytes(size, s.Blobs.Limits().MessageBytes, "message"); err != nil {
			return result, err
		}
	}
	if !validSubmissionContent(in.Text, in.Skills, len(in.Paths) != 0) {
		return result, ErrInvalid
	}
	if in.RequestID == "" {
		in.RequestID = id.New("msg")
	}
	role, owner, name := "user", "", ""
	if source != nil {
		role, owner = "clara", source.Agent
	}
	messageID := inputMessageKey(conversation, role, in.RequestID, in.ReplyTo, source != nil && source.Approve)
	result.MessageID = messageID
	raw, err := json.Marshal(in)
	if err != nil {
		return result, err
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(raw))
	originalFingerprint := fingerprint
	files := make([]MessageAttachment, 0, len(in.Paths))
	for _, name := range in.Paths {
		clean, err := blob.Clean(name)
		if err != nil || clean == "/" {
			return result, ErrInvalid
		}
		files = append(files, MessageAttachment{Path: clean, Name: path.Base(clean)})
	}
	skills, _ := json.Marshal(in.Skills)
	write := s.DB.Write
	if answerTx != nil {
		write = func(_ context.Context, fn func(*ent.Tx) error) error { return fn(answerTx) }
	}
	err = write(ctx, func(tx *ent.Tx) error {
		if answerTx == nil {
			if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
				return err
			}
		}
		if source != nil {
			delegator, err := tx.Run.Query().Where(run.IDEQ(source.Run), run.ConversationIDEQ(owner), run.StateEQ(run.StateRunning),
				run.KindEQ(run.KindClara), run.HasConversationWith(conv.AccountIDEQ(account))).WithConversation().Only(ctx)
			if err != nil {
				return err
			}
			name = delegator.Edges.Conversation.Title
			existing, err := tx.Delegation.Query().Where(delegation.SourceRunIDEQ(source.Run), delegation.CallIDEQ(source.Call)).Only(ctx)
			if err == nil {
				if existing.RequestHash != source.hash(conversation, raw) {
					return apperror.Wrap(ErrInvalid, "delegation_arguments_changed", "A delegation cannot reuse a call ID with different arguments", nil)
				}
				receipt, err := readDelegationReceipt(ctx, tx.Client(), existing)
				if err != nil {
					return err
				}
				result = SubmissionResult{TurnID: receipt.TurnID, MessageID: receipt.MessageID, Status: receipt.Status, dispatch: &receipt}
				return nil
			}
			if !ent.IsNotFound(err) {
				return err
			}
		}
		c, err := lockOwnedConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if source != nil && c.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if source != nil {
			if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
				return err
			}
			if err := requireSharedMemory(ctx, tx.Client(), account, conversation); err != nil {
				return err
			}
		}
		if c.Kind == "clara" {
			cleared, err := clearedClaraInput(ctx, tx, conversation, messageID)
			if err != nil {
				return err
			}
			if cleared != "" {
				result.MessageID, result.Status = cleared, string(sub.StatusRemoved)
				return nil
			}
			c.PlanMode = false
		}
		if source != nil && source.Approve {
			exists, err := tx.Message.Query().Where(msg.ConversationIDEQ(conversation), msg.KeyEQ(messageID)).Exist(ctx)
			if err == nil && !exists {
				exists, err = tx.Submission.Query().Where(sub.ConversationIDEQ(conversation), sub.KeyEQ(messageID)).Exist(ctx)
			}
			if err != nil {
				return err
			}
			if exists {
				return ErrStalePlan
			}
		}
		existing, err := tx.Submission.Query().Where(sub.ConversationIDEQ(conversation), sub.KeyEQ(messageID)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		var prior *ent.Message
		if existing != nil {
			result.MessageID = existing.Key
		}
		if existing == nil || existing.Fingerprint == "" {
			prior, err = tx.Message.Query().Where(msg.ConversationIDEQ(conversation), msg.KeyEQ(messageID)).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if prior != nil {
				result.MessageID = prior.Key
			}
		}
		if in.KnowledgeContext == nil {
			switch {
			case existing != nil:
				in.KnowledgeContext, err = DecodeKnowledgeContext(existing.KnowledgeContext)
			case in.WithdrawnMessageID != "":
				withdrawn, readErr := tx.Submission.Query().Where(sub.ConversationIDEQ(conversation), sub.KeyEQ(in.WithdrawnMessageID),
					sub.StatusEQ(sub.StatusRemoved)).Only(ctx)
				if readErr != nil {
					return readErr
				}
				in.KnowledgeContext, err = DecodeKnowledgeContext(withdrawn.KnowledgeContext)
			case prior != nil:
				in.KnowledgeContext, err = DecodeKnowledgeContext(prior.KnowledgeContext)
			default:
				in.KnowledgeContext, err = ConversationKnowledgeContext(c)
			}
			if err != nil {
				return err
			}
			if in.KnowledgeContext == nil {
				in.KnowledgeContext = &KnowledgeReference{}
			}
		}
		resolved, err := json.Marshal(in)
		if err != nil {
			return err
		}
		fingerprint = fmt.Sprintf("%x", sha256.Sum256(resolved))
		if existing != nil {
			previous := existing.Fingerprint
			result.TurnID, result.Status = existing.TurnID, string(existing.Status)
			if previous == "" {
				return checkExistingSubmission(ctx, tx, prior, in, files)
			}
			if previous != fingerprint && previous != originalFingerprint {
				return ErrInvalid
			}
			return nil
		}
		if prior != nil {
			if err := checkExistingSubmission(ctx, tx, prior, in, files); err != nil {
				return err
			}
			result.TurnID = prior.TurnID
			result.Status = "delivered"
			unread, err := tx.TurnInput.Query().Where(turninput.DeliveredEQ(false), turninput.HasMessageWith(msg.KeyEQ(result.MessageID))).Exist(ctx)
			if err != nil {
				return err
			}
			if unread {
				result.Status = "steering"
			}
			return nil
		}
		if c.Locked {
			return ErrLocked
		}
		if c.Archived {
			return ErrArchived
		}
		stopping, err := conversationStopping(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if stopping && answerTx == nil && (source == nil || source.Approve || source.Revise) {
			return ErrBusy
		}
		rewriting, err := contextOperationRunning(ctx, tx.Client(), conversation)
		if err != nil {
			return err
		}
		pendingEdit, err := pendingTurnEditExists(ctx, tx.Client(), conversation)
		if err != nil {
			return err
		}
		mode, queueAction := in.Mode, in.QueueAction
		if rewriting || stopping || pendingEdit {
			mode, queueAction = "queue", ""
		}
		if source != nil && (source.Approve || source.Revise) {
			if rewriting || pendingEdit {
				return ErrBusy
			}
			if err := requirePendingPlan(ctx, tx, c, in.ReplyTo); err != nil {
				return err
			}
		}
		if err := s.canSubmit(ctx, tx, c); err != nil {
			return err
		}
		project, err := readProject(ctx, tx.Client(), account, c.GroupID)
		if err != nil {
			return err
		}
		root := workspaceRoot(project)
		if err := s.validateComposerReferences(ctx, tx.Client(), c, in.ComposerContent); err != nil {
			return err
		}
		if err := s.validateSubmissionKnowledge(ctx, tx.Client(), c, in); err != nil {
			return err
		}
		reply, quote := in.ReplyTo, in.questionQuote
		if isQuestionMessageID(reply) {
			question, err := readQuestionMessage(ctx, tx.Client(), account, conversation, reply)
			if err != nil {
				return err
			}
			// Questions are timeline events. Keep the quote without recording an answer.
			reply, quote = "", question.Body
		} else if reply != "" {
			if _, err := replyMessage(ctx, tx.Client(), conversation, reply); err != nil {
				return err
			}
		}
		if in.WithdrawnMessageID != "" {
			withdrawn, err := tx.Submission.Query().Where(sub.ConversationIDEQ(conversation), sub.KeyEQ(in.WithdrawnMessageID),
				sub.StatusEQ(sub.StatusRemoved)).Only(ctx)
			if err != nil {
				return err
			}
			quote = withdrawn.QuestionQuote
			in.questionTurnID = withdrawn.QuestionTurnID
			if withdrawn.Body == in.Text {
				in.questionReplies = withdrawn.QuestionReplies
			} else if len(withdrawn.QuestionReplies) == 1 {
				in.questionReplies = withdrawn.QuestionReplies
				in.questionReplies[0].Answer = in.Text
			}
		}
		approval := source != nil && source.Approve
		if mode == "steer" && c.QueuePaused && !approval {
			pending, err := tx.Submission.Query().Where(queuedSubmissions(conversation)...).Count(ctx)
			if err != nil {
				return err
			}
			if pending > 0 && answerTx != nil {
				mode = "queue"
			} else if pending > 0 && queueAction == "" {
				return ErrQueuePaused
			}
			if queueAction != "" && c.QueueVersion != in.QueueVersion {
				return ErrQueueChanged
			}
			if queueAction == "clear" {
				if err := cancelDelegations(ctx, s.DB, tx, conversation, "", storedStatus("delegation_queue_cleared", "Queued messages were cleared.")); err != nil {
					return err
				}
				if err := removeSubmissions(ctx, tx, conversation, ""); err != nil {
					return err
				}
			}
			if mode == "steer" {
				if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(false).Exec(ctx); err != nil {
					return err
				}
				c.QueuePaused = false
			}
		} else if queueAction != "" {
			return ErrQueueChanged
		}
		runtimeMode := c.RuntimeMode
		alias, effort := c.ModelAlias, c.ReasoningEffort
		if in.Selection != nil {
			alias, effort = in.Selection.Alias, in.Selection.Effort
			runtimeMode = in.Selection.RuntimeMode
			if !validRuntime(runtimeMode, c.Kind == conv.KindClara) {
				return ErrInvalid
			}
		}
		if s.SelectModel != nil {
			requested := alias
			alias, err = s.SelectModel(ctx, tx, c.AccountID, requested, effort)
			if in.Selection == nil && effort != "" && errors.Is(err, relay.ErrModel) {
				alias, err = s.SelectModel(ctx, tx, c.AccountID, requested, "")
				if err == nil {
					effort = ""
					err = tx.Conversation.UpdateOneID(conversation).SetReasoningEffort("").Exec(ctx)
				}
			}
			if err != nil {
				return err
			}
		}
		if in.Selection != nil {
			if err := saveSubmittedSelection(ctx, tx, c, *in.Selection); err != nil {
				return err
			}
		}
		created := now()
		if err := s.clearPromptSuggestion(ctx, tx, c); err != nil {
			return err
		}
		captured, err := s.captureInputFiles(ctx, tx, c, root, result.MessageID, files)
		if err != nil {
			return err
		}
		attachments, err := json.Marshal(captured)
		if err != nil {
			return err
		}
		item, err := tx.Submission.Create().SetKey(result.MessageID).SetConversationID(conversation).SetRole(role).
			SetSourceAgentID(owner).SetSourceName(name).SetBody(in.Text).SetReplyTo(reply).SetQuestionQuote(quote).SetQuestionReplies(in.questionReplies).SetQuestionTurnID(in.questionTurnID).
			SetAttachments(attachments).SetDraft(draft).SetComposerContent(in.ComposerContent).SetSkills(skills).SetKnowledgeReferences(encodeKnowledgeReferences(in.KnowledgeReferences)).
			SetKnowledgeContext(encodeKnowledgeContext(in.KnowledgeContext)).
			SetMode(sub.Mode(mode)).SetStatus(sub.StatusQueued).
			SetFingerprint(fingerprint).SetModelAlias(alias).SetReasoningEffort(effort).SetRuntimeMode(runtimeMode).SetPlanMode(c.PlanMode && !approval).SetCreatedAt(created).Save(ctx)
		if err != nil {
			return err
		}
		if c.Kind == conv.KindClara {
			if err := upsertResidentInput(ctx, tx, conversation, item.Key, item.Role, "", created); err != nil {
				return err
			}
		}
		if source != nil {
			create := tx.Delegation.Create().SetID(source.ID()).SetSourceAgentID(owner).SetSourceRunID(source.Run).
				SetCallID(source.Call).SetRequestHash(source.hash(conversation, raw)).
				SetTargetID(conversation).SetTargetTitle(c.Title).SetMessageID(result.MessageID).SetCreatedAt(created)
			if err := s.saveAssignment(ctx, tx, source, c, in.Text, create); err != nil {
				return err
			}
			if source.replacedUnread {
				// Keep the replacement in the run that held the original input.
				mode = "steer"
			}
			store.MarkChangeAfterCommit(ctx, tx)
		}
		var turn string
		turn, err = activeRunID(ctx, tx.Client(), conversation)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		var pendingPlan *ent.ConversationPlan
		if mode == "queue" && turn == "" {
			pendingPlan, err = pendingConversationPlan(ctx, tx.Client(), c)
			if err != nil {
				return err
			}
		}
		if !rewriting && !stopping && !pendingEdit && (mode == "steer" || (turn == "" && pendingPlan == nil)) && (!c.QueuePaused || approval) && !c.Paused {
			next := result.MessageID
			var planID string
			if turn == "" && source == nil && answerTx == nil && queueAction == "" && pendingPlan == nil {
				nextSubmission, err := nextQueuedSubmission(ctx, tx, conversation)
				if err != nil {
					return err
				}
				next = nextSubmission
			}
			if turn == "" && mode == "steer" && source == nil && answerTx == nil {
				planID, err = planForDirectMessage(ctx, tx, c)
				if err != nil {
					return err
				}
			}
			if err := s.attachSubmission(ctx, tx, c, next, turn, planID); err != nil && !((source != nil && !approval || answerTx != nil) && errors.Is(err, ErrBusy)) {
				return err
			}
		}
		titleText := in.Text
		if in.ComposerContent != nil {
			titleText = strings.TrimSpace(draft)
		}
		if err := setConversationTitleFallback(ctx, tx, conversation, titleText, files); err != nil {
			return err
		}
		if err := queueChanged(ctx, s.DB, tx, conversation); err != nil {
			return err
		}
		submission, err := tx.Submission.Get(ctx, item.ID)
		if err != nil {
			return err
		}
		result.TurnID, result.Status = submission.TurnID, string(submission.Status)
		if source != nil && source.Revise && submission.Status == sub.StatusQueued {
			// A revision accepted while all execution slots are busy must be
			// eligible for promotion once the delegating Agent releases its slot.
			if _, err := discardPendingPlans(ctx, tx, conversation); err != nil {
				return err
			}
			if err := planChanged(ctx, s.DB, tx, conversation, ""); err != nil {
				return err
			}
		}
		if source != nil {
			result.dispatch = &DispatchReceipt{ID: source.ID(), MessageID: result.MessageID, TurnID: result.TurnID, Status: result.Status}
			return result.dispatch.readQueueState(ctx, tx.Client(), conversation)
		}
		return nil
	})
	return result, err
}

// A direct send can be retried through the queue with the same request ID.
func checkExistingSubmission(ctx context.Context, tx *ent.Tx, existing *ent.Message, in SubmitInput, files []MessageAttachment) error {
	if existing == nil {
		return nil
	}
	attachments, err := messageBatchFiles(ctx, tx.Client(), existing.ConversationID, existing)
	if err != nil {
		return err
	}
	knowledgeContext, err := DecodeKnowledgeContext(existing.KnowledgeContext)
	if err != nil {
		return err
	}
	if existing.Body != in.Text || existing.ReplyTo != in.ReplyTo || !sameInputFiles(attachments[existing.Key], files) || in.Mode != "steer" || in.QueueAction != "" || len(in.KnowledgeReferences) != 0 ||
		!bytes.Equal(encodeKnowledgeContext(knowledgeContext), encodeKnowledgeContext(in.KnowledgeContext)) {
		return ErrInvalid
	}
	return nil
}

func (s *Service) canSubmit(ctx context.Context, tx *ent.Tx, chat *ent.Conversation) error {
	if chat.Kind == conv.KindClara {
		if err := RequirePersonalAgent(ctx, tx.Client(), chat.AccountID); err != nil {
			return err
		}
	}
	blocked, err := tx.Run.Query().Where(run.ConversationIDEQ(chat.ID), unconfirmedRun(),
		run.HasConversationWith(conv.PausedEQ(false))).Exist(ctx)
	if err != nil {
		return err
	}
	if blocked {
		return ErrConfirmation
	}
	return nil
}

func nextQueuedSubmission(ctx context.Context, tx *ent.Tx, conversation string) (string, error) {
	item, err := tx.Submission.Query().Where(queuedSubmissions(conversation)...).Order(ent.Asc(sub.FieldID)).First(ctx)
	if err != nil {
		return "", err
	}
	return item.Key, nil
}

func steeringMessageKey(chat *ent.Conversation, activeTurn, key string) string {
	if chat.Kind == conv.KindOrdinary && activeTurn != "" {
		return key
	}
	return ""
}

func (s *Service) attachSubmission(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, message, turn, planID string) error {
	if turn != "" && chat.Kind == conv.KindClara {
		tick, err := isBackgroundTickRun(ctx, tx.Client(), turn)
		if err != nil || tick {
			return err
		}
	}
	item, err := tx.Submission.Query().Where(queuedSubmissions(chat.ID)...).Where(sub.KeyEQ(message)).Only(ctx)
	if err != nil {
		return err
	}
	steeringKey := steeringMessageKey(chat, turn, message)
	if turn != "" && item.Role == "user" && item.QuestionTurnID == "" {
		if err := tx.Submission.UpdateOneID(item.ID).SetTurnID(turn).Exec(ctx); err != nil {
			return err
		}
		return tx.Run.Update().Where(run.IDEQ(turn), run.WakeAtNEQ(0)).SetWakeAt(0).Exec(ctx)
	}
	if turn == "" {
		if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
			active, err := activeRunCount(ctx, tx.Client(), chat.AccountID)
			if err != nil {
				return err
			}
			if active >= limit {
				return ErrBusy
			}
		}
		turn = id.New("turn")
		if item.QuestionTurnID != "" {
			// Only resume the plan paused by this group, even if Plan mode stayed selected after approval.
			planID, err = tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(chat.ID),
				conversationplan.TurnIDEQ(item.QuestionTurnID), conversationplan.StateEQ(planPaused)).OnlyID(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
		}
		if isApprovalMessage(chat.ID, item.Key, item.ReplyTo) {
			planID = item.ReplyTo
		}
		selected := *chat
		selected.RuntimeMode = item.RuntimeMode
		if _, err := s.createQueuedRun(ctx, tx, &selected, turn, item.ModelAlias, item.ReasoningEffort, planID == "" && item.PlanMode && chat.Kind == conv.KindOrdinary, planID); err != nil {
			return err
		}
		if planID != "" {
			if err := planChanged(ctx, s.DB, tx, chat.ID, turn); err != nil {
				return err
			}
		}
	}
	// Keep submissions in order across the gap between the final reply and
	// the next run. Delegations and answers have their own scheduling rules.
	if steeringKey == "" && item.Role == "user" && item.QuestionTurnID == "" && planID == "" {
		rows, err := tx.Submission.Query().Where(queuedSubmissions(chat.ID)...).Order(ent.Asc(sub.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > 1 && rows[0].ID == item.ID {
			for _, next := range rows {
				if next.Role != "user" || next.QuestionTurnID != "" || next.ModelAlias != item.ModelAlias ||
					next.RuntimeMode != item.RuntimeMode || next.ReasoningEffort != item.ReasoningEffort || next.PlanMode != item.PlanMode {
					break
				}
				if err := tx.Submission.UpdateOneID(next.ID).SetTurnID(turn).Exec(ctx); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return s.commitSubmission(ctx, tx, chat, item, turn, steeringKey)
}

func (s *Service) commitSubmission(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, item *ent.Submission, turn, steeringKey string) error {
	message := item.Key
	incoming, err := tx.Message.Query().Where(msg.KeyEQ(message)).Only(ctx)
	if ent.IsNotFound(err) {
		var files []MessageAttachment
		if err := json.Unmarshal(item.Attachments, &files); err != nil {
			return err
		}
		create := tx.Message.Create().SetKey(message).SetConversationID(chat.ID).SetTurnID(turn).SetRole(item.Role).
			SetSourceAgentID(item.SourceAgentID).SetSourceName(item.SourceName).SetReplyTo(item.ReplyTo).
			SetQuestionQuote(item.QuestionQuote).SetQuestionReplies(item.QuestionReplies).SetComposerContent(item.ComposerContent).SetKnowledgeReferences(item.KnowledgeReferences).
			SetKnowledgeContext(item.KnowledgeContext).SetCreatedAt(item.CreatedAt)
		if item.Role == "user" {
			selection := ModelSelection{Alias: item.ModelAlias, Effort: item.ReasoningEffort, RuntimeMode: item.RuntimeMode}
			if err := s.prepareUserMessage(ctx, tx, create, chat.ID, selection); err != nil {
				return err
			}
		}
		incoming, err = createMessageBatch(ctx, tx, create, item.Body, files)
	} else if err == nil {
		err = tx.Message.Update().Where(messageBatchRows(message)).SetTurnID(turn).Exec(ctx)
	}
	if err != nil {
		return err
	}
	if err := addRunInput(ctx, tx, incoming, turn); err != nil {
		return err
	}
	if err := tx.Submission.UpdateOneID(item.ID).SetTurnID(turn).SetStatus(sub.StatusSteering).Exec(ctx); err != nil {
		return err
	}
	if item.QuestionTurnID != "" {
		if err := tx.Delegation.Update().Where(delegation.TargetIDEQ(chat.ID), delegation.TurnIDEQ(item.QuestionTurnID), delegation.StatusEQ("pending")).SetTurnID(turn).Exec(ctx); err != nil {
			return err
		}
	}
	if err := tx.Delegation.Update().Where(delegation.MessageIDEQ(message), delegation.StatusEQ("pending")).SetTurnID(turn).Exec(ctx); err != nil {
		return err
	}
	return insertEvent(ctx, s.DB, tx, chat.ID, turn, "message", steeringKey)
}

// Only the sender's unconsumed submissions can return to a draft. The
// conversation lock serializes Stop with withdrawal, submission and delivery.
func returnQueuedInputs(ctx context.Context, tx *ent.Tx, conversation string) error {
	keys, err := tx.Submission.Query().Where(queuedSubmissions(conversation)...).Where(sub.RoleEQ("user")).Select(sub.FieldKey).Strings(ctx)
	if err != nil || len(keys) == 0 {
		return err
	}
	if err := tx.ResidentEvent.Update().Where(residentevent.KeyIn(keys...), residentevent.DeliveredEQ(false)).
		SetDelivered(true).SetRunID("").Exec(ctx); err != nil {
		return err
	}
	return tx.Submission.Update().Where(queuedSubmissions(conversation)...).Where(sub.RoleEQ("user")).SetStatus(sub.StatusReturned).SetTurnID("").Exec(ctx)
}

func hasWaitingInput(ctx context.Context, client *ent.Client, turn string) (bool, error) {
	pending, err := client.TurnInput.Query().Where(turninput.TurnIDEQ(turn), turninput.DeliveredEQ(false)).Exist(ctx)
	if err != nil || pending {
		return pending, err
	}
	return client.Submission.Query().Where(sub.TurnIDEQ(turn), sub.StatusEQ(sub.StatusQueued)).Exist(ctx)
}

func removeSubmissions(ctx context.Context, tx *ent.Tx, conversation, key string) error {
	query := tx.Submission.Query().Where(queuedSubmissions(conversation)...)
	edits := tx.Submission.Query().Where(sub.ConversationIDEQ(conversation), sub.StatusEQ(sub.StatusPendingEdit))
	if key != "" {
		query.Where(sub.KeyEQ(key))
		edits.Where(sub.ReplyToEQ(key))
	}
	reserved, err := edits.Exist(ctx)
	if err != nil {
		return err
	}
	if reserved {
		return ErrBusy
	}
	items, err := query.All(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		if _, err := tx.ConversationFileReference.Delete().Where(ref.ConversationIDEQ(conversation), ref.SubmissionKeyEQ(item.Key)).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Submission.UpdateOneID(item.ID).SetStatus(sub.StatusRemoved).Exec(ctx); err != nil {
			return err
		}
		if err := tx.ResidentEvent.Update().Where(residentevent.KeyEQ(item.Key), residentevent.DeliveredEQ(false)).
			SetDelivered(true).SetRunID("").Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Unread inputs survive the end of a run, including legacy channel submissions.
func releaseInputs(ctx context.Context, db *store.Store, tx *ent.Tx, j job) error {
	if err := tx.Submission.Update().Where(sub.TurnIDEQ(j.turn), sub.StatusEQ(sub.StatusQueued)).SetTurnID("").Exec(ctx); err != nil {
		return err
	}
	if err := tx.ResidentEvent.Update().Where(residentevent.RunIDEQ(j.turn), residentevent.DeliveredEQ(false)).SetRunID("").Exec(ctx); err != nil {
		return err
	}
	current, err := tx.Run.Get(ctx, j.turn)
	if err != nil {
		return err
	}
	pending := []predicate.TurnInput{turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(false)}
	inputs, err := tx.TurnInput.Query().Where(pending...).WithMessage().Order(ent.Asc(turninput.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		message := input.Edges.Message
		if current.PlanID != "" && current.PlanID == message.ReplyTo && isApprovalMessage(j.conversation, message.Key, message.ReplyTo) {
			continue
		}
		files, err := messageBatchJSON(ctx, tx.Client(), message)
		if err != nil {
			return err
		}
		create := tx.Submission.Create().SetKey(message.Key).SetConversationID(message.ConversationID).SetRole(message.Role).
			SetBody(message.Body).SetReplyTo(message.ReplyTo).SetQuestionQuote(message.QuestionQuote).SetQuestionReplies(message.QuestionReplies).SetAttachments(files).
			SetKnowledgeReferences(message.KnowledgeReferences).
			SetKnowledgeContext(message.KnowledgeContext).
			SetDraft(message.Body).SetMode(sub.ModeSteer).SetStatus(sub.StatusQueued).SetModelAlias(current.ModelAlias).
			SetReasoningEffort(current.ReasoningEffort).SetRuntimeMode(current.RuntimeMode).SetPlanMode(current.PlanMode != nil && *current.PlanMode).SetCreatedAt(message.CreatedAt)
		// A retried branch input can enter the queue without an original receipt.
		if message.ComposerContent != nil {
			content := composeInput(message.ComposerContent)
			skills, _ := json.Marshal(content.skills)
			create.SetComposerContent(message.ComposerContent).SetDraft(content.draft).SetSkills(skills)
		}
		if err := create.OnConflictColumns(sub.FieldKey).Update(func(update *ent.SubmissionUpsert) {
			update.SetStatus(sub.StatusQueued).SetTurnID("")
		}).Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := tx.TurnInput.Delete().Where(pending...).Exec(ctx); err != nil {
		return err
	}
	return queueChanged(ctx, db, tx, j.conversation)
}

func (s *Service) promoteQueues(ctx context.Context, filter ...predicate.Conversation) error {
	eligible := []predicate.Conversation{conv.ArchivedEQ(false), conv.LockedEQ(false), conv.PausedEQ(false), conv.QueuePausedEQ(false),
		conv.HasSubmissionsWith(sub.StatusEQ(sub.StatusQueued)),
		conv.Not(conv.HasSubmissionsWith(sub.StatusEQ(sub.StatusPendingEdit))),
		conv.Not(conv.HasPlansWith(conversationplan.StateEQ(planPending))),
		conv.Not(conv.HasRunsWith(run.Or(activeRunState(), unconfirmedRun()))),
		conv.Not(conv.HasContextOperationsWith(activeContextOperationState()))}
	rows, err := s.DB.Conversation.Query().Where(filter...).Where(eligible...).All(store.WithoutDebugLogging(ctx))
	if err != nil {
		return err
	}
	for _, c := range rows {
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, c.AccountID); err != nil {
				return ent.MaskNotFound(err)
			}
			if _, err := s.DB.LockConversation(ctx, tx, c.ID); err != nil {
				return ent.MaskNotFound(err)
			}
			chat, err := tx.Conversation.Query().Where(eligible...).Where(conv.IDEQ(c.ID)).Only(ctx)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			if chat.GroupID != "" {
				if _, err := readProject(ctx, tx.Client(), chat.AccountID, chat.GroupID); err != nil {
					if errors.Is(err, blob.ErrProjectFolderRequired) {
						return nil
					}
					return err
				}
			}
			next, err := nextQueuedSubmission(ctx, tx, chat.ID)
			if err != nil {
				return ent.MaskNotFound(err)
			}
			if err := s.canSubmit(ctx, tx, chat); err != nil {
				return err
			}
			if err := s.attachSubmission(ctx, tx, chat, next, "", ""); err != nil {
				return err
			}
			return queueChanged(ctx, s.DB, tx, chat.ID)
		})
		if err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrPersonalAgent) && !errors.Is(err, ErrConfirmation) {
			return err
		}
	}
	return nil
}

type QueueChange struct {
	Queue     Queue
	Withdrawn *Submission
	Returned  []Submission
}

func (s *Service) ChangeQueue(ctx context.Context, account, conversation, message, action string, version int64, requests ...string) (QueueChange, error) {
	var result QueueChange
	request := ""
	if len(requests) > 0 {
		request = requests[0]
	}
	if len(request) > 100 {
		return result, ErrInvalid
	}
	fingerprint := fmt.Sprintf("%s:%s:%d", action, message, version)
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		c, err := lockOwnedConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if c.Archived {
			return ErrArchived
		}
		if request != "" {
			operation, err := tx.QueueOperation.Query().Where(queueoperation.ConversationIDEQ(conversation), queueoperation.RequestIDEQ(request)).Only(ctx)
			if err == nil {
				if operation.Fingerprint != fingerprint {
					return ErrInvalid
				}
				if err := json.Unmarshal([]byte(operation.Result), &result); err != nil {
					return err
				}
				for i := range result.Queue.Messages {
					result.Queue.Messages[i].restoreComposerContent()
				}
				if result.Withdrawn != nil {
					result.Withdrawn.restoreComposerContent()
				}
				for i := range result.Returned {
					result.Returned[i].restoreComposerContent()
				}
				return nil
			}
			if !ent.IsNotFound(err) {
				return err
			}
		}
		if c.Locked {
			return ErrLocked
		}
		if action == "steer" || action == "resume" {
			if err := ensureNotStopping(ctx, tx, conversation); err != nil {
				return err
			}
			pendingEdit, err := pendingTurnEditExists(ctx, tx.Client(), conversation)
			if err != nil {
				return err
			}
			if pendingEdit {
				return ErrBusy
			}
		}
		q, err := ReadQueue(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if version != q.Version {
			return ErrQueueChanged
		}
		if action == "steer" || action == "resume" {
			if c.GroupID != "" {
				if _, err := readProject(ctx, tx.Client(), account, c.GroupID); err != nil {
					return err
				}
			}
			rewriting, err := contextOperationRunning(ctx, tx.Client(), conversation)
			if err != nil {
				return err
			}
			if rewriting {
				return ErrBusy
			}
		}
		changed := false
		switch action {
		case "resume":
			if c.Paused {
				return ErrBusy
			}
			if err := s.canSubmit(ctx, tx, c); err != nil {
				return err
			}
			if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(false).Exec(ctx); err != nil {
				return err
			}
			changed = c.QueuePaused
		case "take", "take_all":
			if (action == "take") != (message != "") {
				return ErrInvalid
			}
			query := tx.Submission.Query().Where(sub.ConversationIDEQ(conversation), sub.StatusEQ(sub.StatusReturned), sub.RoleEQ("user"))
			if action == "take" {
				query.Where(sub.KeyEQ(message))
			}
			rows, err := query.Order(ent.Asc(sub.FieldID)).All(ctx)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return ErrQueueChanged
			}
			for _, row := range rows {
				item, err := queueItem(row)
				if err != nil {
					return err
				}
				if _, err := tx.ConversationFileReference.Delete().Where(ref.ConversationIDEQ(conversation), ref.SubmissionKeyEQ(row.Key)).Exec(ctx); err != nil {
					return err
				}
				if err := tx.Submission.UpdateOneID(row.ID).SetStatus(sub.StatusRemoved).Exec(ctx); err != nil {
					return err
				}
				if action == "take" {
					result.Withdrawn = &item
				} else {
					result.Returned = append(result.Returned, item)
				}
			}
			changed = true
		case "steer", "remove", "withdraw":
			var item *Submission
			for i := range q.Messages {
				if q.Messages[i].ID == message {
					item = &q.Messages[i]
					break
				}
			}
			if item == nil {
				return ErrQueueChanged
			}
			if action == "withdraw" && item.Role != "user" {
				return apperror.Wrap(ErrInvalid, "queue_personal_agent_draft_invalid", "Personal Agent messages can only be canceled or used to steer a run", nil)
			}
			if action == "steer" {
				if err := s.canSubmit(ctx, tx, c); err != nil {
					return err
				}
				if c.Paused {
					return ErrBusy
				}
				if err := tx.Conversation.UpdateOneID(conversation).SetQueuePaused(false).Exec(ctx); err != nil {
					return err
				}
				var turn string
				activeRun, err := activeRunID(ctx, tx.Client(), conversation)
				if err == nil {
					turn = activeRun
				}
				if err != nil && !ent.IsNotFound(err) {
					return err
				}
				updated, err := tx.Submission.Update().Where(sub.KeyEQ(message), sub.ModeNEQ(sub.ModeSteer)).SetMode(sub.ModeSteer).Save(ctx)
				if err != nil {
					return err
				}
				changed = updated > 0 || c.QueuePaused
				if err := s.attachSubmission(ctx, tx, c, message, turn, ""); err != nil {
					return err
				}
			} else {
				if err := cancelDelegations(ctx, s.DB, tx, conversation, message, storedStatus("delegation_queue_cancelled", "The queued message was canceled.")); err != nil {
					return err
				}
				if err := removeSubmissions(ctx, tx, conversation, message); err != nil {
					return err
				}
				changed = true
				if action == "withdraw" {
					result.Withdrawn = item
				}
			}
		default:
			return ErrInvalid
		}
		if err := queueChanged(ctx, s.DB, tx, conversation); err != nil {
			return err
		}
		result.Queue, err = ReadQueue(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if changed || len(result.Queue.Messages) != len(q.Messages) {
			store.MarkChangeAfterCommit(ctx, tx)
		}
		if request != "" {
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			err = tx.QueueOperation.Create().SetConversationID(conversation).SetRequestID(request).SetFingerprint(fingerprint).SetResult(string(raw)).Exec(ctx)
			return err
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return result, err
}
