package agent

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
	"clara/internal/apperror"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const questionToolName = tool.QuestionTool

type question = tool.Question

const questionMessagePrefix = "question:"

func isQuestionMessageID(key string) bool {
	return strings.HasPrefix(key, questionMessagePrefix)
}

// QuestionMessage exposes a blocking prompt for message actions without
// inserting a second copy into the conversation or the model's history.
func QuestionMessage(row *ent.Event) *ent.Message {
	if row.Kind != "question" || row.TaskID != "" {
		return nil
	}
	var batch tool.QuestionBatch
	if json.Unmarshal([]byte(row.Body), &batch.Questions) != nil || tool.ValidateQuestions(batch.Questions) != nil {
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

func readQuestionMessage(ctx context.Context, client *ent.Client, account, chat, key string) (*ent.Message, error) {
	sequence, err := strconv.ParseInt(strings.TrimPrefix(key, questionMessagePrefix), 10, 64)
	if err != nil || sequence <= 0 {
		return nil, ErrInvalid
	}
	row, err := client.Event.Query().Where(event.IDEQ(sequence), event.KindEQ("question"),
		event.ConversationIDEQ(chat), event.HasConversationWith(conversation.AccountIDEQ(account))).Only(ctx)
	if err != nil {
		return nil, err
	}
	msg := QuestionMessage(row)
	if msg == nil || msg.Key != key {
		return nil, ErrInvalid
	}
	return msg, nil
}

// Older versions suspended an active turn on an unanswered synchronous call.
var errQuestionPending = errors.New("question pending")

type questionRequest struct {
	Sequence, DeadlineMs, ResolvedAt int64
	Answers                          string
}

func readQuestion(ctx context.Context, client *ent.Client, turn, call string) (questionRequest, error) {
	row, err := client.QuestionWait.Query().Where(questionwait.TurnIDEQ(turn), questionwait.CallIDEQ(call)).Only(ctx)
	if err != nil {
		return questionRequest{}, err
	}
	return questionRequest{row.EventSequence, row.DeadlineMs, row.ResolvedAt, row.Answers}, nil
}

func postQuestions(ctx context.Context, db *store.Store, tx *ent.Tx, j job, batch *tool.QuestionBatch) error {
	body, err := json.Marshal(batch.Questions)
	if err != nil {
		return err
	}
	kind := "question.async"
	if batch.Sync {
		kind = "question"
	}
	posted, err := db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: j.conversation, TurnID: j.turn, Kind: kind, Body: string(body), CreatedAt: now(),
	})
	if err != nil {
		return err
	}
	if err := tx.QuestionWait.Create().SetTurnID(j.turn).SetConversationID(j.conversation).
		SetCallID(batch.ID).SetEventSequence(posted.ID).SetAsynchronous(!batch.Sync).Exec(ctx); err != nil {
		return err
	}
	if !batch.Sync {
		return nil
	}
	rows, err := tx.Delegation.Query().Where(delegation.TurnIDEQ(j.turn), delegation.StatusEQ("pending")).Order(delegation.ByID()).All(ctx)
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
			ConversationID: j.conversation, TurnID: j.turn, Status: "waiting_for_input", Read: true,
			QuestionSequence: posted.ID, Questions: body, DispatchID: row.ID, Title: row.TargetTitle, MessageID: row.MessageID,
		}
		if err := delegationEvent(ctx, db, tx, fmt.Sprintf("%s:question:%d", row.ID, posted.ID), row.SourceAgentID, event); err != nil {
			return err
		}
	}
	return nil
}

func asyncQuestionResult(sequence int64) (tool.Result, error) {
	return resultJSON(struct {
		Status           string `json:"status"`
		QuestionSequence string `json:"question_sequence"`
	}{"posted", strconv.FormatInt(sequence, 10)})
}

func (s *Service) recoverQuestions(ctx context.Context, j job, state *checkpoint) error {
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted || !tool.IsQuestion(call.ToolName) {
				continue
			}
			if _, ok := state.Results[call.ToolCallID]; ok {
				continue
			}
			if state.StagedQuestionUsage != nil && j.kind == "ordinary" {
				part, err := tool.RecoverQuestionReceipt(ctx, call)
				if err != nil {
					return err
				}
				state.saveToolResult(part)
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
				receipt, err := asyncQuestionResult(request.Sequence)
				if err != nil {
					return err
				}
				result = receipt.Content
			} else if request.ResolvedAt == 0 {
				return errQuestionPending
			}
			state.saveToolResult(model.ToolResultPart{ToolCallID: call.ToolCallID, Output: model.ToolResultOutputContentText{Text: result}})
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
		_, err = tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation), run.KindEQ(run.KindOrdinary)).Only(ctx)
		if err != nil {
			return err
		}
		async := request.Asynchronous || request.DeadlineMs > 0
		if option.syncOnly && async {
			return apperror.Wrap(ErrInvalid, "question_requires_chat_reply", "The user must answer asynchronous questions in the chat", nil)
		}
		var questions []question
		if err := json.Unmarshal([]byte(request.Edges.Event.Body), &questions); err != nil {
			return err
		}
		clean, err := validateQuestionAnswers(questions, answers, option, s.Blobs.Limits().AnswerBytes)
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
		store.MarkChangeAfterCommit(ctx, tx)
		if err := questionResolutionEvent(ctx, s.DB, tx, conversation, turn, "question.answered", sequence, clean); err != nil {
			return err
		}
		if len(clean) == 0 {
			if !async {
				return finishDelegations(ctx, s.DB, tx, turn, "canceled", "", "", 0)
			}
			return nil
		}
		// Old synchronous checkpoints still consume the original tool result.
		if !async && questions[0].ItemID == "" {
			return nil
		}
		for i := range questions {
			if questions[i].ItemID == "" {
				questions[i].ItemID = tool.QuestionItemID(tool.AsyncQuestionTool, request.CallID, i)
			}
		}
		body, quote := questionReplyText(questions, clean)
		in := SubmitInput{Text: body, questionQuote: quote, questionReplies: tool.QuestionBatch{Questions: questions}.Replies(clean)}
		if !async {
			in.questionTurnID = turn
			if _, err := activeRunID(ctx, tx.Client(), conversation); err == nil {
				in.Mode = "queue"
			} else if !ent.IsNotFound(err) {
				return err
			}
		}
		_, err = s.enqueue(ctx, account, conversation, in, nil, tx)
		return err
	})
	if err == nil {
		s.signal()
	}
	return err
}

func validateQuestionAnswers(questions []question, answers map[string]string, options QuestionAnswerOptions, limit int) (map[string]string, error) {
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
		if err := checkInputBytes(len(answer), limit, "answer"); err != nil {
			return nil, err
		}
		if !answered || strings.TrimSpace(answer) == "" {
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

func questionResolutionEvent(ctx context.Context, db *store.Store, tx *ent.Tx, conversation, turn, kind string, sequence int64, answers map[string]string) error {
	body, err := json.Marshal(struct {
		QuestionSequence string            `json:"question_sequence"`
		Answers          map[string]string `json:"answers"`
	}{strconv.FormatInt(sequence, 10), answers})
	if err != nil {
		return err
	}
	_, err = db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: conversation, TurnID: turn, Kind: kind, Body: string(body), CreatedAt: now(),
	})
	return err
}

func cancelSynchronousQuestions(ctx context.Context, db *store.Store, tx *ent.Tx, j job) error {
	waits := tx.QuestionWait.Query().Where(questionwait.TurnIDEQ(j.turn), questionwait.DeadlineMsEQ(0), questionwait.Asynchronous(false), questionwait.ResolvedAtEQ(0))
	rows, err := waits.Order(questionwait.ByEventSequence()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := tx.QuestionWait.UpdateOneID(row.ID).SetResolvedAt(now()).SetAnswers("").Exec(ctx); err != nil {
			return err
		}
		if err := questionResolutionEvent(ctx, db, tx, j.conversation, j.turn, "question.canceled", row.EventSequence, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}

func (state *checkpoint) pauseForQuestions(batch *tool.QuestionBatch) {
	state.Questions = batch
	state.Complete, state.Final = true, ""
	state.PlanOutcome, state.PlanSummary = "", ""
	if state.Runtime != nil {
		state.Runtime.WakeAt = 0
	}
}
