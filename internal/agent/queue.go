package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-code/pkg/util/id"
)

var ErrQueueChanged = errors.New("队列已发生变化，请重新确认")
var ErrQueuePaused = errors.New("队列已暂停，请选择保留或清空队列后发送")

type ComposerSkill struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type Submission struct {
	ID            string              `json:"id"`
	Role          string              `json:"role"`
	SourceAgentID string              `json:"source_agent_id,omitempty"`
	SourceName    string              `json:"source_name,omitempty"`
	Text          string              `json:"text"`
	ReplyTo       string              `json:"replyTo"`
	QuestionQuote string              `json:"questionQuote,omitempty"`
	Attachments   []MessageAttachment `json:"attachments"`
	Draft         string              `json:"draft"`
	Skills        []ComposerSkill     `json:"skills"`
	CreatedAt     int64               `json:"createdAt"`
}

type Queue struct {
	Messages []Submission `json:"messages"`
	Paused   bool         `json:"paused"`
	Version  int64        `json:"version"`
}

type SubmitInput struct {
	Text, ReplyTo, RequestID, Mode, QueueAction string
	QueueVersion                                int64
	Paths                                       []string
	Draft                                       *string
	Skills                                      []ComposerSkill
	Selection                                   *ModelSelection
	WithdrawnMessageID                          string `json:",omitempty"`
	questionQuote                               string
}

type SubmissionResult struct{ TurnID, MessageID, Status string }

func ReadQueue(ctx context.Context, tx query.DBTX, conversation string) (Queue, error) {
	var result Queue
	queue, err := query.New(tx).AgentQueueState(ctx, conversation)
	if err != nil {
		return result, err
	}
	result.Paused, result.Version = queue.QueuePaused != 0, queue.QueueVersion
	rows, err := query.New(tx).AgentQueuedSubmissions(ctx, conversation)
	if err != nil {
		return result, err
	}
	for _, row := range rows {
		var item Submission
		var files, skills string
		item.ID, item.Role, item.SourceAgentID, item.SourceName, item.Text, item.ReplyTo, files, item.Draft, skills, item.CreatedAt = row.ID, row.Role, row.SourceAgentID, row.SourceName, row.Body, row.ReplyTo, row.Attachments, row.Draft, row.Skills, row.CreatedAt
		item.QuestionQuote = row.QuestionQuote
		if err := json.Unmarshal([]byte(files), &item.Attachments); err != nil {
			return result, err
		}
		if err := json.Unmarshal([]byte(skills), &item.Skills); err != nil {
			return result, err
		}
		result.Messages = append(result.Messages, item)
	}
	return result, nil
}

func queueChanged(ctx context.Context, tx *sql.Tx, conversation string) error {
	if err := query.New(tx).BumpAgentQueue(ctx, query.BumpAgentQueueParams{UpdatedAt: now(), ID: conversation}); err != nil {
		return err
	}
	return insertEvent(ctx, tx, conversation, "", "queue", "")
}

func (s *Service) MessageQueue(ctx context.Context, account, conversation string) (Queue, error) {
	var result Queue
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation}); err != nil {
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

func (s *Service) submitQuestionAnswer(ctx context.Context, tx *sql.Tx, account, conversation, body, quote string) error {
	_, err := s.enqueue(ctx, account, conversation, SubmitInput{Text: body, questionQuote: quote}, nil, tx)
	return err
}

func (s *Service) enqueue(ctx context.Context, account, conversation string, in SubmitInput, source *dispatchSource, answerTx *sql.Tx) (SubmissionResult, error) {
	var result SubmissionResult
	if answerTx == nil {
		in.Text = strings.TrimSpace(in.Text)
	}
	if in.Mode == "" {
		in.Mode = "steer"
	}
	if (in.Mode != "steer" && in.Mode != "queue") || (in.QueueAction != "" && in.QueueAction != "keep" && in.QueueAction != "clear") ||
		(strings.TrimSpace(in.Text) == "" && len(in.Paths) == 0) || len(in.Text) > 65536 || len(in.RequestID) > 100 || len(in.Paths) > 10 || len(in.Skills) > 100 {
		return result, ErrInvalid
	}
	if in.QueueAction != "" && in.Mode != "steer" {
		return result, ErrInvalid
	}
	if in.WithdrawnMessageID != "" && in.ReplyTo != "" {
		return result, ErrInvalid
	}
	draft := in.Text
	if in.Draft != nil {
		draft = *in.Draft
	}
	if len(draft) > 65536 {
		return result, ErrInvalid
	}
	for _, skill := range in.Skills {
		if skill.Name == "" || skill.Path == "" || len(skill.Name)+len(skill.Path) > 4096 {
			return result, ErrInvalid
		}
	}
	if in.RequestID == "" {
		in.RequestID = id.New("msg")
	}
	role, owner, name := "user", "", ""
	if source != nil {
		role, owner = "clara", source.Agent
	}
	result.MessageID = conversation + ":" + role + ":" + in.RequestID
	if source != nil && source.Approve {
		result.MessageID = approvalMessageID(conversation, in.ReplyTo)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return result, err
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(raw))
	files := make([]MessageAttachment, 0, len(in.Paths))
	for _, name := range in.Paths {
		clean, err := blob.Clean(name)
		if err != nil || clean == "/" {
			return result, ErrInvalid
		}
		files = append(files, MessageAttachment{Path: clean, Name: path.Base(clean)})
	}
	attachments, _ := json.Marshal(files)
	skills, _ := json.Marshal(in.Skills)
	write := s.DB.Transaction
	if answerTx != nil {
		write = func(_ context.Context, fn func(*sql.Tx) error) error { return fn(answerTx) }
	} else if len(files) > 0 {
		write = func(ctx context.Context, fn func(*sql.Tx) error) error {
			return s.DB.Atomic(ctx, []db.Module{db.Files}, fn)
		}
	}
	err = write(ctx, func(tx *sql.Tx) error {
		if source != nil {
			delegatorName, err := query.New(tx).AgentDelegatorName(ctx, query.AgentDelegatorNameParams{RunID: source.Run, ConversationID: owner, AccountID: account})
			if err != nil {
				return err
			}
			name = delegatorName
			var hash string
			existingDispatch, err := query.New(tx).AgentDispatchByID(ctx, source.ID())
			if err == nil {
				hash, result.MessageID, result.TurnID, result.Status = existingDispatch.RequestHash, existingDispatch.MessageID, existingDispatch.TurnID, existingDispatch.Status
			}
			if err == nil {
				if hash != dispatchHash(conversation, raw, source.Approve) {
					return fmt.Errorf("%w: 同一委派调用不能修改参数", ErrInvalid)
				}
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		c, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if source != nil && c.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if source != nil {
			if err := requireSharedMemory(ctx, query.New(tx), account, conversation); err != nil {
				return err
			}
		}
		if c.Kind == "clara" {
			c.PlanMode = 0
		}
		if source != nil && source.Approve {
			exists, err := query.New(tx).AgentHasSubmissionOrMessage(ctx, result.MessageID)
			if err != nil {
				return err
			}
			if exists != 0 {
				return ErrStalePlan
			}
		}
		var previous string
		existing, queryErr := query.New(tx).AgentExistingSubmission(ctx, result.MessageID)
		err = queryErr
		if err == nil {
			previous, result.TurnID, result.Status = existing.Fingerprint, existing.TurnID, existing.Status
		}
		if err == nil {
			if previous == "" {
				_, _, err := existingSubmission(ctx, tx, result.MessageID, in, files)
				return err
			}
			if previous != fingerprint {
				return ErrInvalid
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		oldTurn, found, err := existingSubmission(ctx, tx, result.MessageID, in, files)
		if err != nil {
			return err
		}
		if found {
			result.TurnID = oldTurn
			result.Status = "delivered"
			var unread bool
			unreadValue, err := query.New(tx).AgentUnreadRunInput(ctx, result.MessageID)
			if err != nil {
				return err
			}
			unread = unreadValue != 0
			if unread {
				result.Status = "steering"
			}
			return nil
		}
		if c.Locked != 0 {
			return ErrLocked
		}
		if c.Archived != 0 {
			return ErrArchived
		}
		rewriting, err := contextOperationRunning(ctx, query.New(tx), conversation)
		if err != nil {
			return err
		}
		mode, queueAction := in.Mode, in.QueueAction
		if rewriting {
			mode, queueAction = "queue", ""
		}
		if source != nil && source.Approve {
			if rewriting {
				return ErrBusy
			}
			if err := approveLatestPlan(ctx, tx, c, in.ReplyTo); err != nil {
				return err
			}
			c.PlanMode = 0
		}
		if err := s.canSubmit(ctx, tx, account, conversation); err != nil {
			return err
		}
		project, err := readProject(ctx, query.New(tx), account, c.GroupID)
		if err != nil {
			return err
		}
		root := workspaceRoot(project)
		if root != "" && len(in.Skills) != 0 {
			return ErrInvalid
		}
		for _, file := range files {
			if _, allowed := agentfs.WorkspaceName(root, file.Path); !allowed {
				return ErrInvalid
			}
			digest, err := query.New(tx).AgentAttachmentDigest(ctx, query.AgentAttachmentDigestParams{AccountID: account, Path: file.Path})
			if err != nil {
				return err
			}
			if !digest.Valid {
				return ErrInvalid
			}
		}
		if in.ReplyTo != "" {
			if _, err := query.New(tx).AgentReplyExists(ctx, query.AgentReplyExistsParams{ConversationID: conversation, ID: in.ReplyTo}); err != nil {
				return err
			}
		}
		quote := in.questionQuote
		if in.WithdrawnMessageID != "" {
			quote, err = query.New(tx).AgentWithdrawnQuestionQuote(ctx, query.AgentWithdrawnQuestionQuoteParams{ConversationID: conversation, ID: in.WithdrawnMessageID})
			if err != nil {
				return err
			}
		}
		if mode == "steer" && c.QueuePaused != 0 {
			pending, err := query.New(tx).AgentQueuedSubmissionCount(ctx, conversation)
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
				if err := cancelDelegations(ctx, tx, conversation, "", "排队消息已清空"); err != nil {
					return err
				}
				if err := query.New(tx).RemoveAgentQueuedSubmissions(ctx, conversation); err != nil {
					return err
				}
			}
			if mode == "steer" {
				if err := query.New(tx).ResumeAgentQueue(ctx, conversation); err != nil {
					return err
				}
				c.QueuePaused = 0
			}
		} else if queueAction != "" {
			return ErrQueueChanged
		}
		alias, effort := c.ModelAlias, c.ReasoningEffort
		if in.Selection != nil {
			alias, effort = in.Selection.Alias, in.Selection.Effort
		}
		if s.SelectModel != nil {
			requested := alias
			alias, err = s.SelectModel(ctx, tx, requested, effort)
			if in.Selection == nil && effort != "" && errors.Is(err, relay.ErrModel) {
				alias, err = s.SelectModel(ctx, tx, requested, "")
				if err == nil {
					effort = ""
					err = query.New(tx).ClearAgentReasoningEffort(ctx, conversation)
				}
			}
			if err != nil {
				return err
			}
		}
		if in.Selection != nil {
			if err := query.New(tx).SetAgentModel(ctx, query.SetAgentModelParams{ModelAlias: in.Selection.Alias, ReasoningEffort: effort, ID: conversation}); err != nil {
				return err
			}
		}
		if err := query.New(tx).InsertAgentSubmission(ctx, query.InsertAgentSubmissionParams{
			ID: result.MessageID, ConversationID: conversation, Role: role,
			SourceAgentID: owner, SourceName: name, Body: in.Text,
			ReplyTo: in.ReplyTo, QuestionQuote: quote, Attachments: string(attachments), Draft: draft,
			Skills: string(skills), Mode: mode, Status: "queued",
			Fingerprint: fingerprint, ModelAlias: alias, ReasoningEffort: effort,
			PlanMode: c.PlanMode, CreatedAt: now(),
		}); err != nil {
			return err
		}
		if source != nil {
			if err := query.New(tx).InsertAgentDelegation(ctx, query.InsertAgentDelegationParams{
				ID: source.ID(), SourceAgentID: owner, SourceRunID: source.Run,
				CallID: source.Call, RequestHash: dispatchHash(conversation, raw, source.Approve), TargetID: conversation,
				TargetTitle: c.Title, MessageID: result.MessageID, CreatedAt: now(),
			}); err != nil {
				return err
			}
		}
		var turn string
		turn, err = query.New(tx).AgentActiveRun(ctx, conversation)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !rewriting && (mode == "steer" || turn == "") && c.QueuePaused == 0 && c.Paused == 0 {
			next := result.MessageID
			if mode == "queue" {
				nextSubmission, err := query.New(tx).AgentNextSubmission(ctx, conversation)
				if err != nil {
					return err
				}
				next = nextSubmission
			}
			if err := s.attachSubmission(ctx, tx, account, conversation, next, turn); err != nil && !(source != nil && errors.Is(err, ErrBusy)) {
				return err
			}
		}
		if err := setConversationTitleFallback(ctx, query.New(tx), conversation, in.Text, files); err != nil {
			return err
		}
		if err := queueChanged(ctx, tx, conversation); err != nil {
			return err
		}
		submission, err := query.New(tx).AgentSubmissionStatus(ctx, result.MessageID)
		if err != nil {
			return err
		}
		result.TurnID, result.Status = submission.TurnID, submission.Status
		return nil
	})
	return result, err
}

// Older clients may retry a submission whose receipt predates the queue schema.
func existingSubmission(ctx context.Context, tx *sql.Tx, message string, in SubmitInput, files []MessageAttachment) (string, bool, error) {
	var turn, body, reply, raw string
	existing, err := query.New(tx).AgentExistingMessage(ctx, message)
	if err == nil {
		turn, body, reply, raw = existing.TurnID, existing.Body, existing.ReplyTo, existing.Attachments
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var attachments []MessageAttachment
	if err := json.Unmarshal([]byte(raw), &attachments); err != nil {
		return "", true, err
	}
	if body != in.Text || reply != in.ReplyTo || !slices.Equal(attachments, files) || in.Mode != "steer" || in.QueueAction != "" {
		return "", true, ErrInvalid
	}
	return turn, true, nil
}

func (s *Service) canSubmit(ctx context.Context, tx *sql.Tx, account, conversation string) error {
	var blocked bool
	blockedValue, err := query.New(tx).AgentHasUnconfirmedRunWhenActive(ctx, conversation)
	if err != nil {
		return err
	}
	blocked = blockedValue != 0
	if blocked {
		return ErrConfirmation
	}
	if s.QuotaTokensPerMonth > 0 {
		used, err := monthUsage(ctx, tx, account)
		if err != nil {
			return err
		}
		if used >= s.QuotaTokensPerMonth {
			return ErrTokenQuota
		}
	}
	return nil
}

func (s *Service) attachSubmission(ctx context.Context, tx *sql.Tx, account, conversation, message, turn string) error {
	var role, owner, name, body, reply, attachments, alias, effort string
	var plan, created int64
	submission, err := query.New(tx).AgentSubmissionForRun(ctx, query.AgentSubmissionForRunParams{ID: message, ConversationID: conversation})
	if err != nil {
		return err
	}
	role, owner, name, body, reply, attachments, alias, effort, plan, created = submission.Role, submission.SourceAgentID, submission.SourceName, submission.Body, submission.ReplyTo, submission.Attachments, submission.ModelAlias, submission.ReasoningEffort, submission.PlanMode, submission.CreatedAt
	if turn == "" {
		if s.QuotaConcurrentTurns > 0 {
			active, err := query.New(tx).AgentActiveRunCount(ctx, account)
			if err != nil {
				return err
			}
			if active >= int64(s.QuotaConcurrentTurns) {
				return ErrBusy
			}
		}
		turn = id.New("turn")
		if err := query.New(tx).InsertQueuedAgentRun(ctx, query.InsertQueuedAgentRunParams{
			RunID: turn, ConversationID: conversation, StartedAt: now(),
			ModelAlias: alias, ReasoningEffort: effort, PlanMode: sql.NullInt64{Int64: plan, Valid: true},
		}); err != nil {
			return err
		}
	}
	if err := query.New(tx).InsertAgentSubmissionMessage(ctx, query.InsertAgentSubmissionMessageParams{
		ID: message, ConversationID: conversation, TurnID: turn,
		Role: role, SourceAgentID: owner, SourceName: name,
		Body: body, ReplyTo: reply, QuestionQuote: submission.QuestionQuote, Attachments: attachments,
		CreatedAt: created,
	}); err != nil {
		return err
	}
	if err := query.New(tx).InsertAgentRunInput(ctx, query.InsertAgentRunInputParams{TurnID: turn, MessageID: message}); err != nil {
		return err
	}
	if err := query.New(tx).SteerAgentSubmission(ctx, query.SteerAgentSubmissionParams{TurnID: turn, ID: message}); err != nil {
		return err
	}
	if err := query.New(tx).LinkAgentDelegationRun(ctx, query.LinkAgentDelegationRunParams{TurnID: turn, MessageID: message}); err != nil {
		return err
	}
	return insertEvent(ctx, tx, conversation, turn, "message", "")
}

// Unread inputs survive the end of a run, including legacy channel submissions.
func releaseInputs(ctx context.Context, tx *sql.Tx, j job) error {
	if err := query.New(tx).ReleaseAgentResidentEvents(ctx, j.turn); err != nil {
		return err
	}
	if err := query.New(tx).RequeueAgentRunInputs(ctx, j.turn); err != nil {
		return err
	}
	if err := query.New(tx).DeleteUnreadAgentRunInputs(ctx, j.turn); err != nil {
		return err
	}
	return queueChanged(ctx, tx, j.conversation)
}

func (s *Service) promoteQueues(ctx context.Context) error {
	rows, err := s.DB.Q.AgentsWithQueuedSubmissions(ctx)
	if err != nil {
		return err
	}
	for _, c := range rows {
		err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
			var message string
			nextSubmission, err := query.New(tx).AgentQueuePromotionCandidate(ctx, c.ID)
			if err == nil {
				message = nextSubmission
			}
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := s.canSubmit(ctx, tx, c.AccountID, c.ID); err != nil {
				return err
			}
			if err := s.attachSubmission(ctx, tx, c.AccountID, c.ID, message, ""); err != nil {
				return err
			}
			return queueChanged(ctx, tx, c.ID)
		})
		if err != nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrTokenQuota) && !errors.Is(err, ErrConfirmation) {
			return err
		}
	}
	return nil
}

type QueueChange struct {
	Queue     Queue
	Withdrawn *Submission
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
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		c, err := query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if c.Archived != 0 {
			return ErrArchived
		}
		if request != "" {
			var prior, raw string
			operation, err := query.New(tx).AgentQueueOperation(ctx, query.AgentQueueOperationParams{ConversationID: conversation, RequestID: request})
			if err == nil {
				prior, raw = operation.Fingerprint, operation.Result
			}
			if err == nil {
				if prior != fingerprint {
					return ErrInvalid
				}
				return json.Unmarshal([]byte(raw), &result)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if c.Locked != 0 {
			return ErrLocked
		}
		q, err := ReadQueue(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if version != q.Version {
			return ErrQueueChanged
		}
		if action == "steer" || action == "resume" {
			rewriting, err := contextOperationRunning(ctx, query.New(tx), conversation)
			if err != nil {
				return err
			}
			if rewriting {
				return ErrBusy
			}
		}
		switch action {
		case "resume":
			if c.Paused != 0 {
				return ErrBusy
			}
			if err := s.canSubmit(ctx, tx, account, conversation); err != nil {
				return err
			}
			if err := query.New(tx).ResumeAgentQueue(ctx, conversation); err != nil {
				return err
			}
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
			if action == "withdraw" && item.Role == "clara" {
				return fmt.Errorf("%w: 主 Agent 的消息只能取消或引导，不能转为用户草稿", ErrInvalid)
			}
			if action == "steer" {
				if err := s.canSubmit(ctx, tx, account, conversation); err != nil {
					return err
				}
				if c.Paused != 0 {
					return ErrBusy
				}
				if err := query.New(tx).ResumeAgentQueue(ctx, conversation); err != nil {
					return err
				}
				var turn string
				activeRun, err := query.New(tx).AgentActiveRun(ctx, conversation)
				if err == nil {
					turn = activeRun
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if err := query.New(tx).ChangeAgentSubmissionToSteer(ctx, message); err != nil {
					return err
				}
				if err := s.attachSubmission(ctx, tx, account, conversation, message, turn); err != nil {
					return err
				}
			} else {
				if err := cancelDelegations(ctx, tx, conversation, message, "排队消息已取消"); err != nil {
					return err
				}
				if err := query.New(tx).RemoveAgentSubmission(ctx, message); err != nil {
					return err
				}
				if action == "withdraw" {
					result.Withdrawn = item
				}
			}
		default:
			return ErrInvalid
		}
		if err := queueChanged(ctx, tx, conversation); err != nil {
			return err
		}
		result.Queue, err = ReadQueue(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if request != "" {
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			err = query.New(tx).InsertAgentQueueOperation(ctx, query.InsertAgentQueueOperationParams{ConversationID: conversation, RequestID: request, Fingerprint: fingerprint, Result: string(raw)})
			return err
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return result, err
}
