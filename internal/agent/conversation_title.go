package agent

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara/internal/agent/prompts"
	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/conversationtitlejob"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/submission"
	"clara/internal/db/entstore"
	"clara/internal/logging"
	"clara/internal/relay"
	"clara/pkg/core"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

const (
	conversationTitleTool    = "set_conversation_title"
	conversationTitleEvent   = "conversation.title"
	conversationTitleLimit   = 36
	conversationTitleTimeout = 5 * time.Minute
)

var conversationTitlePrompt = prompts.MustRender("conversation-title.md", nil)

type conversationTitleInput struct {
	UserMessage    string `json:"user_message"`
	AssistantReply string `json:"assistant_reply"`
}

type conversationTitleResult struct {
	Title string `json:"title"`
}

func generateConversationTitle(ctx context.Context, language model.LanguageModel, effort, user, reply string) (string, model.Usage, error) {
	input, err := json.Marshal(conversationTitleInput{UserMessage: user, AssistantReply: reply})
	if err != nil {
		return "", model.Usage{}, err
	}
	choice := model.ToolChoiceAuto
	var options model.ProviderOptions
	if effort != "" {
		options.ReasoningEffort = model.ReasoningEffortOption(model.ReasoningEffort(effort))
	}
	call := model.Call{
		Prompt: []model.Message{model.NewDeveloperMessage(conversationTitlePrompt), model.NewUserMessage(string(input))},
		Tools: []model.Tool{model.FunctionTool{
			Name:        conversationTitleTool,
			Description: "Return the short conversation title.",
			InputSchema: map[string]any{
				"type": "object", "required": []string{"title"}, "additionalProperties": false,
				"properties": map[string]any{
					"title": map[string]any{"type": "string", "minLength": 1, "maxLength": conversationTitleLimit},
				},
			},
		}},
		ToolChoice:      &choice,
		ProviderOptions: options,
	}
	var response *model.Response
	retry := core.RetryWithExponentialBackoffRespectingRetryHeaders[*model.Response](core.DefaultRetryOptions())
	_, err = retry(ctx, func() (*model.Response, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var err error
		response, err = language.Generate(ctx, call)
		return response, err
	})
	if response == nil {
		return "", model.Usage{}, errors.Join(ErrInvalid, err)
	}
	if err != nil {
		return "", response.Usage, err
	}
	if response.FinishReason == model.FinishReasonError || response.FinishReason == model.FinishReasonLength || response.FinishReason == model.FinishReasonContentFilter {
		return "", response.Usage, ErrInvalid
	}
	calls := response.Content.ToolCalls()
	if len(calls) != 1 || calls[0].ToolName != conversationTitleTool || calls[0].Invalid || calls[0].ProviderExecuted {
		return "", response.Usage, ErrInvalid
	}
	var output conversationTitleResult
	if err := json.Unmarshal([]byte(calls[0].Input), &output, json.RejectUnknownMembers(true)); err != nil {
		return "", response.Usage, err
	}
	title := strings.TrimSpace(output.Title)
	if title == "" || utf8.RuneCountInString(title) > conversationTitleLimit || strings.ContainsFunc(title, titleLineBreakOrControl) {
		return "", response.Usage, ErrInvalid
	}
	return title, response.Usage, nil
}

func titleLineBreakOrControl(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

type conversationTitleJob struct {
	ConversationID, AccountID, TurnID, ModelAlias, ReasoningEffort string
	UserBody, SubmittedBody, AssistantReply                        string
	Attachments                                                    []MessageAttachment
	Private                                                        bool
}

func (s *Service) nextConversationTitleJob(ctx context.Context) (conversationTitleJob, error) {
	var item conversationTitleJob
	pollCtx := entstore.WithoutDebugLogging(ctx)
	err := s.DB.Read(pollCtx, func(tx *ent.Tx) error {
		pending, err := tx.ConversationTitleJob.Query().Where(
			conversationtitlejob.TurnIDNotNil(),
			conversationtitlejob.HasConversationWith(conversation.LockedEQ(false)),
		).Order(func(j *entsql.Selector) {
			reply := entsql.Table(message.Table).As("title_reply")
			j.Join(reply).OnP(entsql.And(
				entsql.ColumnsEQ(reply.C(message.FieldConversationID), j.C(conversationtitlejob.FieldConversationID)),
				entsql.ColumnsEQ(reply.C(message.FieldTurnID), j.C(conversationtitlejob.FieldTurnID)),
				entsql.EQ(reply.C(message.FieldRole), "assistant"),
				entsql.EQ(reply.C(message.FieldSendKey), ""),
				entsql.EQ(reply.C(message.FieldDeliveryState), ""),
				entsql.IsNull(reply.C(message.FieldAttachment)),
			)).OrderBy(reply.C(message.FieldID))
		}).Unique(false).WithConversation().WithTurn().WithMessage().First(pollCtx)
		if err != nil {
			return err
		}
		chat, turn, input := pending.Edges.Conversation, pending.Edges.Turn, pending.Edges.Message
		answer, err := tx.Message.Query().Where(message.KeyIn(answerMessageKey(turn.ID), turn.ID+":answer"),
			message.ConversationIDEQ(chat.ID)).Only(ctx)
		if err != nil {
			return err
		}
		files, err := messageBatchFiles(ctx, tx.Client(), chat.ID, input)
		if err != nil {
			return err
		}
		item = conversationTitleJob{
			ConversationID: chat.ID, AccountID: chat.AccountID, TurnID: turn.ID,
			ModelAlias: turn.ModelAlias, ReasoningEffort: turn.ReasoningEffort,
			UserBody: input.Body, SubmittedBody: input.Body, AssistantReply: answer.Body,
			Attachments: files[input.Key], Private: pending.Private,
		}
		staged, err := tx.Submission.Query().Where(submission.KeyEQ(input.Key)).Only(ctx)
		if err == nil {
			item.UserBody = staged.Draft
		}
		return ent.MaskNotFound(err)
	})
	return item, err
}

func (s *Service) runConversationTitles(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		item, err := s.nextConversationTitleJob(ctx)
		if err == nil {
			err = s.processConversationTitle(ctx, item, conversationTitleTimeout)
			if err == nil {
				continue
			}
		}
		if !ent.IsNotFound(err) && ctx.Err() == nil {
			s.Log.WarnContext(ctx, "conversation title worker", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
		case <-s.titleWake:
		case <-ticker.C:
		}
	}
}

func (s *Service) processConversationTitle(ctx context.Context, item conversationTitleJob, requestTimeout time.Duration) error {
	work, cancel := context.WithCancel(logging.WithRunID(ctx, item.TurnID))
	s.mu.Lock()
	s.titleConversation, s.titleCancel = item.ConversationID, cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.titleConversation, s.titleCancel = "", nil
		s.mu.Unlock()
	}()

	// The job can be canceled between loading it and registering its cancel function.
	ready, err := s.DB.ConversationTitleJob.Query().Where(
		conversationtitlejob.ConversationIDEQ(item.ConversationID), conversationtitlejob.TurnIDEQ(item.TurnID),
		conversationtitlejob.HasConversationWith(conversation.LockedEQ(false)),
	).Exist(work)
	if work.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	if !ready {
		return nil
	}
	var title string
	var usage model.Usage
	var quotaReached bool
	if limit := s.Limits().QuotaTokensPerMonth; limit > 0 {
		used, err := monthUsage(work, s.DB.Client, item.AccountID)
		if err != nil {
			return err
		}
		quotaReached = used >= limit
	}
	if !quotaReached {
		request, stopRequest := context.WithTimeout(work, requestTimeout)
		title, usage = s.requestConversationTitle(relay.WithConversationTitleRequest(request), item)
		if errors.Is(request.Err(), context.DeadlineExceeded) && work.Err() == nil {
			title = ""
			s.Log.WarnContext(work, "conversation title generation timed out", "conversation_id", item.ConversationID)
		}
		stopRequest()
	}
	for work.Err() == nil {
		if err := s.finishConversationTitle(work, item, title, usage); err == nil {
			s.Log.DebugContext(work, "conversation title job finished", "conversation_id", item.ConversationID, "generated", title != "")
			return nil
		} else if work.Err() == nil {
			s.Log.WarnContext(work, "saving conversation title failed", "conversation_id", item.ConversationID, "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-work.Done():
		case <-time.After(time.Second):
		}
	}
	return nil
}

func (s *Service) requestConversationTitle(ctx context.Context, item conversationTitleJob) (string, model.Usage) {
	if item.Private {
		ctx = relay.WithoutRequestBodyLogging(ctx)
	}
	user := item.UserBody
	if strings.TrimSpace(user) == "" {
		if len(item.Attachments) > 0 {
			user = item.Attachments[0].Name
		} else {
			user = item.SubmittedBody
		}
	}
	if strings.TrimSpace(user) == "" {
		return "", model.Usage{}
	}
	language, err := s.languageModel(ctx, item.AccountID, item.ModelAlias, item.ReasoningEffort)
	if err != nil || language == nil {
		return "", model.Usage{}
	}
	title, usage, err := generateConversationTitle(ctx, language, item.ReasoningEffort, user, item.AssistantReply)
	if err != nil {
		if ctx.Err() == nil {
			s.Log.DebugContext(ctx, "conversation title generation failed", "conversation_id", item.ConversationID, "error_type", fmt.Sprintf("%T", err))
		}
		return "", usage
	}
	return title, usage
}

func (s *Service) finishConversationTitle(ctx context.Context, item conversationTitleJob, title string, usage model.Usage) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, item.AccountID); err != nil {
			return ent.MaskNotFound(err)
		}
		chat, err := lockOwnedConversation(ctx, s.DB, tx, item.AccountID, item.ConversationID)
		if err != nil {
			return ent.MaskNotFound(err)
		}
		if err := recordUsage(ctx, tx, item.AccountID, usage); err != nil {
			return err
		}
		if chat.Locked {
			return nil
		}
		removed, err := tx.ConversationTitleJob.Delete().Where(
			conversationtitlejob.ConversationIDEQ(item.ConversationID), conversationtitlejob.TurnIDEQ(item.TurnID),
		).Exec(ctx)
		if err != nil || removed == 0 {
			return err
		}
		if title != "" && title != chat.Title {
			if err := tx.Conversation.UpdateOneID(chat.ID).SetTitle(title).Exec(ctx); err != nil {
				return err
			}
		}
		return notifyTitleChanged(ctx, s.DB, tx, chat)
	})
}

func cancelConversationTitleJob(ctx context.Context, store *entstore.Store, tx *ent.Tx, conversation string) error {
	pending, err := tx.ConversationTitleJob.Query().Where(conversationtitlejob.ConversationIDEQ(conversation)).
		WithConversation().Only(ctx)
	if err != nil {
		return ent.MaskNotFound(err)
	}
	if err := tx.ConversationTitleJob.DeleteOneID(pending.ID).Exec(ctx); err != nil {
		return err
	}
	if pending.TurnID == nil {
		return nil
	}
	return notifyTitleChanged(ctx, store, tx, pending.Edges.Conversation)
}

func notifyTitleChanged(ctx context.Context, store *entstore.Store, tx *ent.Tx, chat *ent.Conversation) error {
	_, err := store.AppendTimeline(ctx, tx, entstore.TimelineEvent{
		ConversationID: chat.ID, Kind: conversationTitleEvent, CreatedAt: now(),
	})
	if err == nil && !chat.Temporary {
		store.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
	}
	return err
}

func (s *Service) cancelConversationTitle(conversation string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.titleConversation == conversation && s.titleCancel != nil {
		s.titleCancel()
	}
}
