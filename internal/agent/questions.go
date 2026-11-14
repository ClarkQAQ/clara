package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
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

func (s *Service) openQuestion(ctx context.Context, j job, call string, in questionInput, usage model.Usage) (query.AgentQuestionRequestRow, error) {
	var request query.AgentQuestionRequestRow
	body, err := json.Marshal(in.Questions)
	if err != nil {
		return request, err
	}
	err = s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		request, err = q.AgentQuestionRequest(ctx, query.AgentQuestionRequestParams{TurnID: j.turn, CallID: call})
		if err == nil {
			if request.Body != string(body) || (request.DeadlineMs > 0) != (in.TimeoutMS > 0) {
				return ErrInvalid
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		running, err := q.AgentRunIsRunning(ctx, j.turn)
		if err != nil {
			return err
		}
		if running == 0 {
			return context.Canceled
		}
		created := now()
		kind := "question"
		if in.TimeoutMS > 0 {
			kind = "question.async"
			request.DeadlineMs = created + in.TimeoutMS
		}
		request.Sequence, err = q.InsertAgentQuestionEvent(ctx, query.InsertAgentQuestionEventParams{
			ConversationID: j.conversation, TurnID: j.turn, Kind: kind, Body: string(body), CreatedAt: created,
		})
		if err != nil {
			return err
		}
		if err := q.InsertAgentQuestionWait(ctx, query.InsertAgentQuestionWaitParams{
			TurnID: j.turn, ConversationID: j.conversation, CallID: call, Sequence: request.Sequence, DeadlineMs: request.DeadlineMs,
		}); err != nil {
			return err
		}
		if request.DeadlineMs > 0 {
			return nil
		}
		if err := recordUsage(ctx, tx, j.account, usage); err != nil {
			return err
		}
		if err := chargeGoal(ctx, tx, j.conversation, usage); err != nil {
			return err
		}
		rows, err := q.AgentQuestionDelegations(ctx, j.turn)
		if err != nil {
			return err
		}
		for _, row := range rows {
			event := DelegationEvent{
				ConversationID: j.conversation, TurnID: j.turn, Status: "waiting_for_input", Read: true,
				QuestionSequence: request.Sequence, Questions: body, DispatchID: row.ID, Title: row.TargetTitle, MessageID: row.MessageID,
			}
			if err := delegationEvent(ctx, tx, fmt.Sprintf("%s:question:%d", row.ID, request.Sequence), row.SourceAgentID, event); err != nil {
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

func (s *Service) waitForAsyncQuestion(ctx context.Context, request query.AgentQuestionRequestRow) error {
	if request.ResolvedAt != 0 || now() >= request.DeadlineMs {
		return ctx.Err()
	}
	wait, cancel := context.WithDeadline(ctx, time.UnixMilli(request.DeadlineMs))
	defer cancel()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		resolved, err := s.DB.Q.AgentQuestionResolvedAt(wait, request.Sequence)
		if err != nil {
			if wait.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if resolved != 0 {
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
			request, err := s.DB.Q.AgentQuestionRequest(ctx, query.AgentQuestionRequestParams{TurnID: j.turn, CallID: call.ToolCallID})
			if errors.Is(err, sql.ErrNoRows) {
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
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		conversationState, err := mutableConversation(ctx, q, account, conversation)
		if err != nil {
			return err
		}
		if conversationState.Archived != 0 {
			return ErrArchived
		}
		if conversationState.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		request, err := q.AgentOpenQuestionForAnswer(ctx, query.AgentOpenQuestionForAnswerParams{
			AccountID: account, ConversationID: conversation, TurnID: turn, Sequence: sequence,
		})
		if err != nil {
			return err
		}
		if option.syncOnly && request.DeadlineMs > 0 {
			return fmt.Errorf("%w: 异步问题由用户在聊天中回答", ErrInvalid)
		}
		var questions []question
		if err := json.Unmarshal([]byte(request.Body), &questions); err != nil {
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
		if err := q.ResolveAgentQuestion(ctx, query.ResolveAgentQuestionParams{ResolvedAt: now(), Answers: string(raw), Sequence: sequence}); err != nil {
			return err
		}
		if err := questionResolutionEvent(ctx, tx, conversation, turn, "question.answered", sequence, clean); err != nil {
			return err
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

func questionResolutionEvent(ctx context.Context, tx *sql.Tx, conversation, turn, kind string, sequence int64, answers map[string]string) error {
	body, err := json.Marshal(struct {
		QuestionSequence string            `json:"question_sequence"`
		Answers          map[string]string `json:"answers"`
	}{strconv.FormatInt(sequence, 10), answers})
	if err != nil {
		return err
	}
	return insertEvent(ctx, tx, conversation, turn, kind, string(body))
}

func cancelSynchronousQuestions(ctx context.Context, tx *sql.Tx, j job) error {
	sequences, err := query.New(tx).CancelAgentSynchronousQuestions(ctx, query.CancelAgentSynchronousQuestionsParams{TurnID: j.turn, ResolvedAt: now()})
	if err != nil {
		return err
	}
	for _, sequence := range sequences {
		if err := questionResolutionEvent(ctx, tx, j.conversation, j.turn, "question.canceled", sequence, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}
