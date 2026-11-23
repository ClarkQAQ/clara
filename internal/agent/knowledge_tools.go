package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"clara-cloud/internal/agentfs"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

const (
	knowledgeReadPageTool    = "knowledge_read_page"
	knowledgeEditPageTool    = "knowledge_edit_page"
	knowledgeManageSpaceTool = "knowledge_manage_space"
	knowledgeManagePageTool  = "knowledge_manage_page"
	knowledgeResultPrefix    = "knowledge-result:"
	knowledgeResultLimit     = 16 << 10
	knowledgeRequestBudget   = 36 << 10
	knowledgeUnavailable     = "This knowledge source is unavailable for this turn."
)

type knowledgePayload struct {
	text      string
	failed    bool
	workspace []agentfs.Access
}

// knowledgeSession retains authorized source results for the current turn.
// Checkpoints and conversation activity contain only their temporary handles.
type knowledgeSession struct {
	service *Service
	job     job
	mu      sync.Mutex
	results map[string]knowledgePayload
	order   []string
	used    atomic.Bool
}

func newKnowledgeSession(service *Service, j job) *knowledgeSession {
	return &knowledgeSession{service: service, job: j, results: make(map[string]knowledgePayload)}
}

func (k *knowledgeSession) protectResult(result tool.Result, payload knowledgePayload) (tool.Result, error) {
	if len(result.Content) > knowledgeResultLimit {
		return tool.ErrorResult("The knowledge result is too large. Narrow your search."), nil
	}
	resultID := id.New("wiki")
	k.mu.Lock()
	if len(k.order) == 12 {
		delete(k.results, k.order[0])
		k.order = k.order[1:]
	}
	k.order = append(k.order, resultID)
	payload.text = result.Content
	payload.failed = result.IsError
	k.results[resultID] = payload
	k.mu.Unlock()
	result.Content = "Source retrieved. Its contents are available only for the current authorized turn."
	result.Metadata = knowledgeResultPrefix + resultID
	return result, nil
}

func knowledgePageURL(spaceID, pageID string) string {
	return "/spaces/" + spaceID + "/pages/" + pageID
}

func knowledgeEditID(turn, callID string) string {
	return fmt.Sprintf("agent-%x", sha256.Sum256([]byte(turn+"\x00"+callID)))
}

func knowledgeExpansionBudget(language model.LanguageModel, request requestPrompt, messages []model.Message) int {
	limits := modelCompactor(language)
	if limits.Project != nil {
		messages = limits.Project(messages)
	}
	tools := make([]model.ToolInfo, 0, len(request.tools))
	for _, item := range request.tools {
		tools = append(tools, item.Info())
	}
	estimate, err := prompt.Measure("", messages, tools)
	if err != nil {
		return 0
	}
	budget := knowledgeRequestBudget
	if limits.BudgetBytes > 0 {
		budget = min(budget, (limits.BudgetBytes-estimate.Bytes)/2)
	}
	if limits.BudgetTokens > 0 {
		budget = int(min(int64(budget), limits.BudgetTokens-estimate.Tokens))
	}
	return max(0, budget-128)
}

func (k *knowledgeSession) expand(ctx context.Context, messages []model.Message, language model.LanguageModel, request requestPrompt) []model.Message {
	var out []model.Message
	k.mu.Lock()
	results := make(map[string]knowledgePayload, len(k.results))
	for key, value := range k.results {
		results[key] = value
	}
	k.mu.Unlock()
	var budget int
	if len(results) > 0 {
		budget = knowledgeExpansionBudget(language, request, messages)
	}
	for i := len(messages) - 1; i >= 0; i-- {
		var parts []model.MessagePart
		for n, part := range messages[i].Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok || !strings.HasPrefix(result.ClientMetadata, knowledgeResultPrefix) {
				continue
			}
			item := results[strings.TrimPrefix(result.ClientMetadata, knowledgeResultPrefix)]
			text := "This knowledge excerpt is unavailable. Read it again while you still have access."
			if item.text != "" && k.permitsWorkspaceExpansion(ctx, item.workspace) {
				if len(item.text) <= budget {
					text = item.text
					budget -= len(text)
				} else {
					text = "This knowledge excerpt exceeds the current context budget. Narrow the read scope."
				}
			}
			if parts == nil {
				parts = slices.Clone(messages[i].Content)
			}
			if item.failed {
				result.Output = model.ToolResultOutputContentError{Error: errors.New(text)}
			} else {
				result.Output = model.ToolResultOutputContentText{Text: text}
			}
			result.ClientMetadata = ""
			parts[n] = result
		}
		if parts != nil {
			if out == nil {
				out = slices.Clone(messages)
			}
			out[i].Content = parts
		}
	}
	if out == nil {
		return messages
	}
	return out
}

func knowledgeWriteTool(name string) bool {
	return name == knowledgeEditPageTool || name == knowledgeManageSpaceTool || name == knowledgeManagePageTool
}

func isKnowledgeTool(name string) bool {
	switch name {
	case "knowledge_search", "knowledge_list_spaces", "knowledge_get_space", "knowledge_list_pages", "knowledge_list_trash", knowledgeReadPageTool:
		return true
	default:
		return knowledgeWriteTool(name)
	}
}

func transcriptHasKnowledgeCalls(messages []model.Message) bool {
	for _, message := range messages {
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && isKnowledgeTool(call.ToolName) {
				return true
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok && strings.HasPrefix(result.ClientMetadata, knowledgeResultPrefix) {
				return true
			}
		}
	}
	return false
}

func redactKnowledgeReasoning(messages []model.Message, from int) []model.Message {
	isReasoning := func(part model.MessagePart) bool { return part != nil && part.GetType() == model.ContentTypeReasoning }
	var out []model.Message
	for i := from; i < len(messages); i++ {
		message := messages[i]
		if slices.ContainsFunc(message.Content, isReasoning) {
			if out == nil {
				out = append(make([]model.Message, 0, len(messages)), messages[:i]...)
			}
			message.Content = slices.DeleteFunc(slices.Clone(message.Content), isReasoning)
			if len(message.Content) == 0 {
				continue
			}
		}
		if out != nil {
			out = append(out, message)
		}
	}
	if out == nil {
		return messages
	}
	return out
}

func redactKnowledgeCalls(messages []model.Message, private ...map[string]bool) []model.Message {
	var out []model.Message
	for i, message := range messages {
		var parts []model.MessagePart
		for n, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || !isKnowledgeTool(call.ToolName) && (len(private) == 0 || !private[0][call.ToolCallID]) || call.Input == "{}" {
				continue
			}
			if parts == nil {
				parts = slices.Clone(message.Content)
			}
			call.Input = "{}"
			parts[n] = call
		}
		if parts != nil {
			if out == nil {
				out = slices.Clone(messages)
			}
			out[i].Content = parts
		}
	}
	if out == nil {
		return messages
	}
	return out
}
