package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/delegation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/run"
	"clara/ent/cloud/turninput"
	"clara/internal/agent/checkpoint"
	runevents "clara/internal/agent/events"
	chatlog "clara/internal/agent/history"
	"clara/internal/agent/host"
	turnstate "clara/internal/agent/turn"
	"clara/internal/apperror"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
	questiontool "clara/pkg/tool/question"
)

const QuestionToolName = questiontool.Ask

const questionMessagePrefix = "question:"

func IsQuestionMessageID(key string) bool {
	return strings.HasPrefix(key, questionMessagePrefix)
}

// QuestionMessage exposes a blocking prompt for message actions without
// inserting a second copy into the conversation or the model's history.
func QuestionMessage(row *ent.Event) *ent.Message {
	if row.Kind != "question" || row.TaskID != "" {
		return nil
	}
	var batch questiontool.Batch
	if json.Unmarshal([]byte(row.Body), &batch.Questions) != nil || questiontool.Validate(batch.Questions) != nil {
		return nil
	}
	return &ent.Message{
		Key:            questionMessagePrefix + strconv.FormatInt(row.ID, 10),
		ConversationID: row.ConversationID,
		TurnID:         row.TurnID,
		CreatedAt:      row.CreatedAt,
		Role:           "assistant",
		Body:           batch.Display(),
	}
}

func ReadQuestionMessage(ctx context.Context, client *ent.Client, account, chat, key string) (*ent.Message, error) {
	sequence, err := strconv.ParseInt(strings.TrimPrefix(key, questionMessagePrefix), 10, 64)
	if err != nil || sequence <= 0 {
		return nil, host.ErrInvalid
	}
	row, err := client.Event.Query().Where(event.IDEQ(sequence), event.KindEQ("question"),
		event.ConversationIDEQ(chat), event.HasConversationWith(conversation.AccountIDEQ(account))).Only(ctx)
	if err != nil {
		return nil, err
	}
	msg := QuestionMessage(row)
	if msg == nil || msg.Key != key {
		return nil, host.ErrInvalid
	}
	return msg, nil
}

// Older versions suspended an active turn on an unanswered synchronous call.
var ErrQuestionPending = errors.New("question pending")

type QuestionRequest struct {
	Sequence, DeadlineMs, ResolvedAt int64
	Answers                          string
}

func ReadQuestion(ctx context.Context, client *ent.Client, turn, call string) (QuestionRequest, error) {
	row, err := client.QuestionWait.Query().Where(questionwait.TurnIDEQ(turn), questionwait.CallIDEQ(call)).Only(ctx)
	if err != nil {
		return QuestionRequest{}, err
	}
	return QuestionRequest{row.EventSequence, row.DeadlineMs, row.ResolvedAt, row.Answers}, nil
}

func PostQuestions(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job, batch *questiontool.Batch) error {
	body, err := json.Marshal(batch.Questions)
	if err != nil {
		return err
	}
	kind := "question.async"
	if batch.Sync {
		kind = "question"
	}
	posted, err := db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: j.Conversation, TurnID: j.Turn, Kind: kind, Body: string(body), CreatedAt: host.Now(),
	})
	if err != nil {
		return err
	}
	if err := tx.QuestionWait.Create().SetTurnID(j.Turn).SetConversationID(j.Conversation).
		SetCallID(batch.ID).SetEventSequence(posted.ID).SetAsynchronous(!batch.Sync).Exec(ctx); err != nil {
		return err
	}
	if !batch.Sync {
		return nil
	}
	rows, err := tx.Delegation.Query().Where(delegation.TurnIDEQ(j.Turn), delegation.StatusEQ("pending")).Order(delegation.ByID()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		delivered, err := tx.TurnInput.Query().Where(turninput.DeliveredEQ(true),
			turninput.HasMessageWith(message.KeyEQ(row.MessageID))).Exist(ctx)
		if err != nil {
			return err
		}
		if !delivered {
			continue
		}
		event := DelegationEvent{
			ConversationID: j.Conversation, TurnID: j.Turn, Status: "waiting_for_input", Read: true,
			QuestionSequence: posted.ID, Questions: body, DispatchID: row.ID, Title: row.TargetTitle, MessageID: row.MessageID,
		}
		if err := delegationEvent(ctx, db, tx, fmt.Sprintf("%s:question:%d", row.ID, posted.ID), row.SourceAgentID, event); err != nil {
			return err
		}
	}
	return nil
}

func (r QuestionRequest) receipt() (string, error) {
	if r.DeadlineMs <= 0 {
		return r.Answers, nil
	}
	result, err := tool.JSONResult(struct {
		Status           string `json:"status"`
		QuestionSequence string `json:"question_sequence"`
	}{"posted", strconv.FormatInt(r.Sequence, 10)})
	return result.Content, err
}

func (s *Service) RecoverQuestions(ctx context.Context, j turnstate.Job, state *checkpoint.State) error {
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || !questiontool.IsTool(call.ToolName) {
				continue
			}
			if _, ok := state.Results[call.ToolCallID]; ok {
				continue
			}
			request, err := ReadQuestion(ctx, s.DB.Client, j.Turn, call.ToolCallID)
			if ent.IsNotFound(err) {
				delete(state.Effects, call.ToolCallID)
				continue
			}
			if err != nil {
				return err
			}
			if request.DeadlineMs <= 0 && request.ResolvedAt == 0 {
				return ErrQuestionPending
			}
			result, err := request.receipt()
			if err != nil {
				return err
			}
			state.SaveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: result}})
		}
	}
	return nil
}

// RecoverStoppedQuestions preserves answers already recorded for a stopped turn.
// Unanswered calls stay available for interruption handling.
func RecoverStoppedQuestions(ctx context.Context, client *ent.Client, turn string, state *checkpoint.State) error {
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || call.ToolName != QuestionToolName || state.SavedToolResult(call.ToolCallID).Output != nil {
				continue
			}
			question, err := ReadQuestion(ctx, client, turn, call.ToolCallID)
			if ent.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			answers, err := question.receipt()
			if err != nil {
				return err
			}
			if answers != "" {
				state.SaveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: answers}})
			}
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
		return host.ErrInvalid
	}
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		conversationState, err := runevents.MutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if conversationState.Archived {
			return host.ErrArchived
		}
		if conversationState.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		request, err := tx.QuestionWait.Query().Where(questionwait.ConversationIDEQ(conversation),
			questionwait.TurnIDEQ(turn), questionwait.EventSequenceEQ(sequence)).WithEvent().Only(ctx)
		if err != nil {
			return err
		}
		_, err = tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation), run.KindEQ(run.KindOrdinary)).Only(ctx)
		if err != nil {
			return err
		}
		async := request.Asynchronous || request.DeadlineMs > 0
		if option.syncOnly && async {
			return apperror.Wrap(host.ErrInvalid, "question_requires_chat_reply", "The user must answer asynchronous questions in the chat", nil)
		}
		var questions []questiontool.Question
		if err := json.Unmarshal([]byte(request.Edges.Event.Body), &questions); err != nil {
			return err
		}
		clean, err := ValidateQuestionAnswers(questions, answers, option, s.Blobs.Limits().AnswerBytes)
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
			return host.ErrInvalid
		}
		if err := tx.QuestionWait.UpdateOneID(request.ID).SetResolvedAt(host.Now()).SetAnswers(string(raw)).Exec(ctx); err != nil {
			return err
		}
		store.MarkChangeAfterCommit(ctx, tx)
		if err := questionResolutionEvent(ctx, s.DB, tx, conversation, turn, "question.answered", sequence, clean); err != nil {
			return err
		}
		if len(clean) == 0 {
			if !async {
				return FinishDelegations(ctx, s.DB, tx, turn, "canceled", "", "", 0)
			}
			return nil
		}
		// Old synchronous checkpoints still consume the original tool result.
		if !async && questions[0].ItemID == "" {
			return nil
		}
		for i := range questions {
			if questions[i].ItemID == "" {
				questions[i].ItemID = questiontool.ItemID(questiontool.AskAsync, request.CallID, i)
			}
		}
		body, quote := questionReplyText(questions, clean)
		in := SubmitInput{Text: body, QuestionQuote: quote, questionReplies: questiontool.Batch{Questions: questions}.Replies(clean)}
		if !async {
			in.questionTurnID = turn
			if _, err := runevents.ActiveRunID(ctx, tx.Client(), conversation); err == nil {
				in.Mode = "queue"
			} else if !ent.IsNotFound(err) {
				return err
			}
		}
		_, err = s.EnqueueSubmission(ctx, account, conversation, in, nil, tx)
		return err
	})
	if err == nil {
		s.Signal()
	}
	return err
}

func ValidateQuestionAnswers(questions []questiontool.Question, answers map[string]string, options QuestionAnswerOptions, limit int) (map[string]string, error) {
	clean := make(map[string]string, len(answers))
	if options.Dismiss {
		if len(answers) != 0 || len(options.SkippedIDs) != 0 {
			return nil, host.ErrInvalid
		}
		return clean, nil
	}
	skipped := make(map[string]bool, len(options.SkippedIDs))
	for _, id := range options.SkippedIDs {
		if skipped[id] {
			return nil, host.ErrInvalid
		}
		skipped[id] = true
	}
	if len(questions) != len(answers)+len(skipped) {
		return nil, host.ErrInvalid
	}
	for _, question := range questions {
		answer, answered := answers[question.ID]
		if skipped[question.ID] {
			if answered {
				return nil, host.ErrInvalid
			}
			continue
		}
		if err := chatlog.CheckInputBytes(len(answer), limit, "answer"); err != nil {
			return nil, err
		}
		if !answered || strings.TrimSpace(answer) == "" {
			return nil, host.ErrInvalid
		}
		clean[question.ID] = answer
	}
	return clean, nil
}

func questionReplyText(questions []questiontool.Question, answers map[string]string) (body, quote string) {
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

func questionResolutionEvent(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, kind string, sequence int64, answers map[string]string) error {
	body, err := json.Marshal(struct {
		QuestionSequence string            `json:"question_sequence"`
		Answers          map[string]string `json:"answers"`
	}{strconv.FormatInt(sequence, 10), answers})
	if err != nil {
		return err
	}
	_, err = db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: conversation, TurnID: turn, Kind: kind, Body: string(body), CreatedAt: host.Now(),
	})
	return err
}

func CancelSynchronousQuestions(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job) error {
	waits := tx.QuestionWait.Query().Where(questionwait.TurnIDEQ(j.Turn), questionwait.DeadlineMsEQ(0), questionwait.Asynchronous(false), questionwait.ResolvedAtEQ(0))
	rows, err := waits.Order(questionwait.ByEventSequence()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := tx.QuestionWait.UpdateOneID(row.ID).SetResolvedAt(host.Now()).SetAnswers("").Exec(ctx); err != nil {
			return err
		}
		if err := questionResolutionEvent(ctx, db, tx, j.Conversation, j.Turn, "question.canceled", row.EventSequence, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}
