package agent

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/query"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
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
	response, err := language.Generate(ctx, model.Call{
		Prompt: []model.Message{model.NewSystemMessage(conversationTitlePrompt), model.NewUserMessage(string(input))},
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

func (s *Service) runConversationTitles(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		item, err := s.DB.Q.AgentConversationTitleJob(ctx)
		if err == nil {
			err = s.processConversationTitle(ctx, item, conversationTitleTimeout)
			if err == nil {
				continue
			}
		}
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			s.Log.WarnContext(ctx, "conversation title worker", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
		case <-s.titleWake:
		case <-ticker.C:
		}
	}
}

func (s *Service) processConversationTitle(ctx context.Context, item query.AgentConversationTitleJobRow, requestTimeout time.Duration) error {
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
	_, err := s.DB.Q.AgentConversationTitleJobReady(work, query.AgentConversationTitleJobReadyParams{
		ConversationID: item.ConversationID, TurnID: item.TurnID,
	})
	if errors.Is(err, sql.ErrNoRows) || work.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	var title string
	var usage model.Usage
	var quotaReached bool
	if s.QuotaTokensPerMonth > 0 {
		used, err := monthUsage(work, s.DB, item.AccountID)
		if err != nil {
			return err
		}
		quotaReached = used >= s.QuotaTokensPerMonth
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

func (s *Service) requestConversationTitle(ctx context.Context, item query.AgentConversationTitleJobRow) (string, model.Usage) {
	if item.Private != 0 {
		ctx = relay.WithoutRequestBodyLogging(ctx)
	}
	user := item.UserBody
	if strings.TrimSpace(user) == "" {
		var attachments []MessageAttachment
		if err := json.Unmarshal([]byte(item.Attachments), &attachments); err == nil && len(attachments) > 0 {
			user = attachments[0].Name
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

func (s *Service) finishConversationTitle(ctx context.Context, item query.AgentConversationTitleJobRow, title string, usage model.Usage) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		conversation, err := q.Conversation(ctx, query.ConversationParams{ID: item.ConversationID, AccountID: item.AccountID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := recordUsage(ctx, tx, item.AccountID, usage); err != nil {
			return err
		}
		removed, err := q.RemoveAgentConversationTitleJob(ctx, query.RemoveAgentConversationTitleJobParams{
			ConversationID: item.ConversationID, TurnID: item.TurnID,
		})
		if err != nil || removed == 0 {
			return err
		}
		if title != "" && title != conversation.Title {
			if err := q.RenameAgentConversation(ctx, query.RenameAgentConversationParams{ID: item.ConversationID, Title: title}); err != nil {
				return err
			}
		}
		return insertEvent(ctx, tx, item.ConversationID, "", conversationTitleEvent, "")
	})
}

func cancelConversationTitleJob(ctx context.Context, tx *sql.Tx, conversation string) error {
	pending, err := query.New(tx).CancelAgentConversationTitleJob(ctx, conversation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || pending == 0 {
		return err
	}
	return insertEvent(ctx, tx, conversation, "", conversationTitleEvent, "")
}

func (s *Service) cancelConversationTitle(conversation string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.titleConversation == conversation && s.titleCancel != nil {
		s.titleCancel()
	}
}
