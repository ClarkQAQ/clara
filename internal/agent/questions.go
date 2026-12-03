package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/delegation"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/questionwait"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/turninput"
	"clara/internal/db/entstore"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const questionToolName = "request_user_input"
const pendingQuestionResult = "clara-cloud:waiting-for-question"

var errQuestionPending = errors.New("question pending")

type question struct {
	ID                 string   `json:"id" jsonschema:"Unique identifier within this group."`
	Text               string   `json:"text" jsonschema:"The question shown to the user."`
	Options            []string `json:"options,omitempty" jsonschema:"Choices shown as buttons. Omit for a text-only question. The user can also enter their own answer."`
	OptionDescriptions []string `json:"option_descriptions,omitempty" jsonschema:"Optional descriptions in the same order as options."`
	Recommended        string   `json:"recommended,omitempty" jsonschema:"The option to mark as recommended."`
}

type questionInput struct {
	Questions []question `json:"questions" jsonschema:"One to three related questions."`
	TimeoutMS int64      `json:"timeout_ms,omitempty" jsonschema:"Milliseconds to wait. A positive value posts an asynchronous question and waits at most that long. Omitted or zero waits synchronously for a tool result and is allowed only in Plan Mode."`
}

func (s *Service) questionTool(ctx context.Context, j job, usage *model.Usage) tool.Tool {
	description := "Ask one to three related questions, with or without choices. Set a positive timeout_ms to post asynchronously. Use 1 for the shortest wait. The answer arrives as a regular user message that quotes the question."
	if j.inPlanMode() {
		description += " Omit timeout_ms or set it to 0 only for a blocking decision. The synchronous tool result maps question IDs to answers. Skipped questions are omitted."
	} else {
		description += " Execution Mode requires a positive timeout_ms."
	}
	definition := tool.Definition{Name: questionToolName, Description: description, Effects: []tool.Effect{tool.EffectInteraction}}
	base := tool.Func(definition, func(context.Context, questionInput) (tool.Result, error) { return tool.Result{}, nil })
	return callTool{Tool: base, invoke: func(toolCtx context.Context, call model.ToolCall) (tool.Result, error) {
		validated := tool.Func(definition, func(toolCtx context.Context, in questionInput) (tool.Result, error) {
			if err := in.validate(); err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if in.TimeoutMS == 0 && !j.inPlanMode() {
				return tool.ErrorResult("Synchronous questions require Plan Mode. Set a positive timeout_ms to ask asynchronously."), nil
			}
			if call.ID == "" {
				return tool.ErrorResult("Missing question tool call ID."), nil
			}
			request, err := s.openQuestion(toolCtx, j, call.ID, in, *usage)
			if err != nil {
				return tool.Result{}, err
			}
			if request.DeadlineMs > 0 {
				if err := s.waitForAsyncQuestion(ctx, request); err != nil {
					return tool.Result{}, err
				}
				return asyncQuestionResult(request.Sequence)
			}
			if request.ResolvedAt == 0 {
				return tool.Result{Metadata: pendingQuestionResult}, nil
			}
			return tool.TextResult(request.Answers), nil
		})
		return validated.Run(toolCtx, call)
	}}
}

func (in questionInput) validate() error {
	if in.TimeoutMS < 0 || in.TimeoutMS > math.MaxInt64/int64(time.Millisecond) {
		return errors.New("timeout_ms must be a non-negative duration in milliseconds")
	}
	if len(in.Questions) == 0 || len(in.Questions) > 3 {
		return errors.New("provide one to three questions")
	}
	seen := make(map[string]bool, len(in.Questions))
	for _, q := range in.Questions {
		if strings.TrimSpace(q.ID) == "" || len(q.ID) > 64 || seen[q.ID] || strings.TrimSpace(q.Text) == "" || len(q.Text) > 2048 || len(q.Options) > 4 {
			return errors.New("invalid question")
		}
		seen[q.ID] = true
		for _, option := range q.Options {
			if strings.TrimSpace(option) == "" || len(option) > 256 {
				return errors.New("invalid question option")
			}
		}
		if q.Recommended != "" && !slices.Contains(q.Options, q.Recommended) {
			return errors.New("recommended must name one of the options")
		}
		if len(q.OptionDescriptions) != 0 && len(q.OptionDescriptions) != len(q.Options) {
			return errors.New("option_descriptions must match options by position")
		}
		for _, description := range q.OptionDescriptions {
			if len(description) > 1024 {
				return errors.New("question option description exceeds 1024 bytes")
			}
		}
	}
	return nil
}

type questionRequest struct {
	Sequence, DeadlineMs, ResolvedAt int64
	Answers, Body                    string
}

func readQuestion(ctx context.Context, client *ent.Client, turn, call string) (questionRequest, error) {
	row, err := client.QuestionWait.Query().Where(questionwait.TurnIDEQ(turn), questionwait.CallIDEQ(call)).WithEvent().Only(ctx)
	if err != nil {
		return questionRequest{}, err
	}
	return questionRequest{row.EventSequence, row.DeadlineMs, row.ResolvedAt, row.Answers, row.Edges.Event.Body}, nil
}

func (s *Service) openQuestion(ctx context.Context, j job, call string, in questionInput, usage model.Usage) (questionRequest, error) {
	var request questionRequest
	body, err := json.Marshal(in.Questions)
	if err != nil {
		return request, err
	}
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, j.account); err != nil {
			return err
		}
		if _, err := lockOwnedConversation(ctx, s.DB, tx, j.account, j.conversation); err != nil {
			return err
		}
		request, err = readQuestion(ctx, tx.Client(), j.turn, call)
		if err == nil {
			if request.Body != string(body) || (request.DeadlineMs > 0) != (in.TimeoutMS > 0) {
				return ErrInvalid
			}
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		running, err := tx.Run.Get(ctx, j.turn)
		if err != nil {
			return err
		}
		if running.State != run.StateRunning || running.ConversationID != j.conversation {
			return context.Canceled
		}
		created := now()
		kind := "question"
		if in.TimeoutMS > 0 {
			kind = "question.async"
			request.DeadlineMs = created + in.TimeoutMS
		}
		posted, err := s.DB.AppendTimeline(ctx, tx, entstore.TimelineEvent{
			ConversationID: j.conversation, TurnID: j.turn, Kind: kind, Body: string(body), CreatedAt: created,
		})
		if err != nil {
			return err
		}
		request.Sequence = posted.ID
		if err := tx.QuestionWait.Create().SetTurnID(j.turn).SetConversationID(j.conversation).
			SetCallID(call).SetEventSequence(posted.ID).SetDeadlineMs(request.DeadlineMs).Exec(ctx); err != nil {
			return err
		}
		if request.DeadlineMs > 0 {
			return nil
		}
		if err := recordUsage(ctx, tx, j.account, usage); err != nil {
			return err
		}
		if err := chargeGoal(ctx, s.DB, tx, j.conversation, usage); err != nil {
			return err
		}
		s.DB.NotifyAccountActivityAfterCommit(tx, j.account)
		rows, err := tx.Delegation.Query().Where(delegation.TurnIDEQ(j.turn), delegation.StatusEQ("pending")).Order(delegation.ByID()).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			delivered, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(true),
				turninput.HasMessageWith(message.KeyEQ(row.MessageID))).Exist(ctx)
			if err != nil {
				return err
			}
			if !delivered {
				continue
			}
			event := DelegationEvent{
				ConversationID: j.conversation, TurnID: j.turn, Status: "waiting_for_input", Read: true,
				QuestionSequence: request.Sequence, Questions: body, DispatchID: row.ID, Title: row.TargetTitle, MessageID: row.MessageID,
			}
			if err := delegationEvent(ctx, s.DB, tx, fmt.Sprintf("%s:question:%d", row.ID, request.Sequence), row.SourceAgentID, event); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return request, err
}

func asyncQuestionResult(sequence int64) (tool.Result, error) {
	return resultJSON(struct {
		Status           string `json:"status"`
		QuestionSequence string `json:"question_sequence"`
	}{"posted", strconv.FormatInt(sequence, 10)})
}

func (s *Service) waitForAsyncQuestion(ctx context.Context, request questionRequest) error {
	if request.ResolvedAt != 0 || now() >= request.DeadlineMs {
		return ctx.Err()
	}
	wait, cancel := context.WithDeadline(ctx, time.UnixMilli(request.DeadlineMs))
	defer cancel()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	pollCtx := entstore.WithoutDebugLogging(wait)
	for {
		row, err := s.DB.QuestionWait.Query().Where(questionwait.EventSequenceEQ(request.Sequence)).Only(pollCtx)
		if err != nil {
			if wait.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if row.ResolvedAt != 0 {
			return nil
		}
		select {
		case <-wait.Done():
			return ctx.Err()
		case <-poll.C:
		}
	}
}

func (s *Service) recoverQuestions(ctx context.Context, j job, state *checkpoint) error {
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ToolName != questionToolName {
				continue
			}
			if _, ok := state.Results[call.ToolCallID]; ok {
				continue
			}
			request, err := readQuestion(ctx, s.DB.Client, j.turn, call.ToolCallID)
			if ent.IsNotFound(err) {
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if err != nil {
				return err
			}
			result := request.Answers
			if request.DeadlineMs > 0 {
				if err := s.waitForAsyncQuestion(ctx, request); err != nil {
					return err
				}
				receipt, err := asyncQuestionResult(request.Sequence)
				if err != nil {
					return err
				}
				result = receipt.Content
			} else if request.ResolvedAt == 0 {
				return errQuestionPending
			}
			if state.Results == nil {
				state.Results = make(map[string]model.Message)
			}
			state.Results[call.ToolCallID] = model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
				model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: result}},
			}}
		}
	}
	return nil
}

type QuestionAnswerOptions struct {
	SkippedIDs []string
	Dismiss    bool
	syncOnly   bool
}

func (s *Service) Answer(ctx context.Context, account, conversation, turn string, sequence int64, answers map[string]string, options ...QuestionAnswerOptions) error {
	var option QuestionAnswerOptions
	if len(options) > 0 {
		option = options[0]
	}
	if sequence <= 0 {
		return ErrInvalid
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		conversationState, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if conversationState.Archived {
			return ErrArchived
		}
		if conversationState.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		request, err := tx.QuestionWait.Query().Where(questionwait.ConversationIDEQ(conversation),
			questionwait.TurnIDEQ(turn), questionwait.EventSequenceEQ(sequence)).WithEvent().Only(ctx)
		if err != nil {
			return err
		}
		current, err := tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation), run.KindEQ(run.KindOrdinary)).Only(ctx)
		if err != nil {
			return err
		}
		if request.DeadlineMs == 0 && current.State != run.StateRunning && (request.ResolvedAt == 0 || request.Answers == "") {
			return &ent.NotFoundError{}
		}
		if option.syncOnly && request.DeadlineMs > 0 {
			return apperror.Wrap(ErrInvalid, "question_requires_chat_reply", "The user must answer asynchronous questions in the chat", nil)
		}
		var questions []question
		if err := json.Unmarshal([]byte(request.Edges.Event.Body), &questions); err != nil {
			return err
		}
		clean, err := validateQuestionAnswers(questions, answers, option)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(clean)
		if err != nil {
			return err
		}
		if request.ResolvedAt != 0 {
			if request.Answers == string(raw) {
				return nil
			}
			return ErrInvalid
		}
		if err := tx.QuestionWait.UpdateOneID(request.ID).SetResolvedAt(now()).SetAnswers(string(raw)).Exec(ctx); err != nil {
			return err
		}
		entstore.MarkChangeAfterCommit(ctx, tx)
		if err := questionResolutionEvent(ctx, s.DB, tx, conversation, turn, "question.answered", sequence, clean); err != nil {
			return err
		}
		if request.DeadlineMs == 0 {
			s.DB.NotifyAccountActivityAfterCommit(tx, account)
		}
		if request.DeadlineMs > 0 && len(clean) > 0 {
			body, quote := questionReplyText(questions, clean)
			return s.submitQuestionAnswer(ctx, tx, account, conversation, body, quote)
		}
		return nil
	})
	if err == nil {
		s.signal()
	}
	return err
}

func validateQuestionAnswers(questions []question, answers map[string]string, options QuestionAnswerOptions) (map[string]string, error) {
	clean := make(map[string]string, len(answers))
	if options.Dismiss {
		if len(answers) != 0 || len(options.SkippedIDs) != 0 {
			return nil, ErrInvalid
		}
		return clean, nil
	}
	skipped := make(map[string]bool, len(options.SkippedIDs))
	for _, id := range options.SkippedIDs {
		if skipped[id] {
			return nil, ErrInvalid
		}
		skipped[id] = true
	}
	if len(questions) != len(answers)+len(skipped) {
		return nil, ErrInvalid
	}
	for _, question := range questions {
		answer, answered := answers[question.ID]
		if skipped[question.ID] {
			if answered {
				return nil, ErrInvalid
			}
			continue
		}
		if !answered || strings.TrimSpace(answer) == "" || len(answer) > 4096 {
			return nil, ErrInvalid
		}
		clean[question.ID] = answer
	}
	return clean, nil
}

func questionReplyText(questions []question, answers map[string]string) (body, quote string) {
	var responses, prompts []string
	for index, question := range questions {
		answer, ok := answers[question.ID]
		if !ok {
			continue
		}
		prefix := ""
		if len(questions) > 1 {
			prefix = strconv.Itoa(index+1) + ". "
		}
		responses = append(responses, prefix+answer)
		prompts = append(prompts, prefix+strings.TrimSpace(question.Text))
	}
	return strings.Join(responses, "\n"), strings.Join(prompts, "\n")
}

func questionResolutionEvent(ctx context.Context, store *entstore.Store, tx *ent.Tx, conversation, turn, kind string, sequence int64, answers map[string]string) error {
	body, err := json.Marshal(struct {
		QuestionSequence string            `json:"question_sequence"`
		Answers          map[string]string `json:"answers"`
	}{strconv.FormatInt(sequence, 10), answers})
	if err != nil {
		return err
	}
	_, err = store.AppendTimeline(ctx, tx, entstore.TimelineEvent{
		ConversationID: conversation, TurnID: turn, Kind: kind, Body: string(body), CreatedAt: now(),
	})
	return err
}

func cancelSynchronousQuestions(ctx context.Context, store *entstore.Store, tx *ent.Tx, j job) error {
	waits := tx.QuestionWait.Query().Where(questionwait.TurnIDEQ(j.turn), questionwait.DeadlineMsEQ(0), questionwait.ResolvedAtEQ(0))
	rows, err := waits.Order(questionwait.ByEventSequence()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := tx.QuestionWait.UpdateOneID(row.ID).SetResolvedAt(now()).SetAnswers("").Exec(ctx); err != nil {
			return err
		}
		if err := questionResolutionEvent(ctx, store, tx, j.conversation, j.turn, "question.canceled", row.EventSequence, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}
