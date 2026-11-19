package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"clara-cloud/internal/knowledge"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

const (
	knowledgeSearchTool    = "knowledge_search"
	knowledgeReadPageTool  = "knowledge_read_page"
	knowledgeEditPageTool  = "knowledge_edit_page"
	knowledgeResultPrefix  = "knowledge-result:"
	knowledgeResultLimit   = 16 << 10
	knowledgeRequestBudget = 36 << 10
	knowledgeUnavailable   = "该资料对这一轮不可用。"
)

type knowledgePayload struct {
	text     string
	scope    []knowledge.Reference
	observed *knowledgeObservation
}

type knowledgeObservation struct {
	page     KnowledgeReference
	revision int64
}

// knowledgeSession keeps source text outside the persisted transcript. Tool results
// carry opaque handles. The host expands them only in the current model request.
type knowledgeSession struct {
	service *Service
	job     job
	mu      sync.Mutex
	results map[string]knowledgePayload
	order   []string
	seen    map[KnowledgeReference]int64
}

func newKnowledgeSession(service *Service, j job) *knowledgeSession {
	return &knowledgeSession{service: service, job: j, results: make(map[string]knowledgePayload), seen: make(map[KnowledgeReference]int64)}
}

func (k *knowledgeSession) transient(value any, scope []knowledge.Reference, observed *knowledgeObservation) (tool.Result, error) {
	result, err := resultJSON(value)
	if err != nil {
		return tool.Result{}, err
	}
	if len(result.Content) > knowledgeResultLimit {
		return tool.ErrorResult("资料结果过长，请缩小搜索范围。"), nil
	}
	resultID := id.New("wiki")
	k.mu.Lock()
	if len(k.order) == 12 {
		delete(k.results, k.order[0])
		k.order = k.order[1:]
	}
	k.order = append(k.order, resultID)
	k.results[resultID] = knowledgePayload{text: result.Content, scope: slices.Clone(scope), observed: observed}
	k.mu.Unlock()
	result.Content = "资料已查找。正文仅供当前授权轮次使用。"
	result.Metadata = knowledgeResultPrefix + resultID
	return result, nil
}

type knowledgeSearchInput struct {
	Query   string `json:"query" description:"Short keyword or phrase to find in the sources selected for this turn."`
	SpaceID string `json:"space_id,omitempty" description:"Optional selected space ID to narrow the search."`
	Cursor  string `json:"cursor,omitempty" description:"Cursor returned by the previous search with the same query and scope."`
}

type knowledgeReadInput struct {
	SpaceID  string `json:"space_id" description:"Space ID supplied by the host or by knowledge_search."`
	PageID   string `json:"page_id" description:"Page ID supplied by the host or by knowledge_search."`
	Offset   int    `json:"offset,omitempty" description:"Use next_offset from the preceding result to continue reading."`
	Revision int64  `json:"revision,omitempty" description:"The last result's revision when continuing at next_offset."`
	MaxBytes int    `json:"max_bytes,omitempty" description:"Maximum Markdown bytes in this response. Defaults to 2048. Request less when context is limited."`
}

type knowledgeEditInput struct {
	BaseRevision *int64 `json:"base_revision" description:"Revision returned by knowledge_read_page for the current page in this turn."`
	OldText      string `json:"old_text,omitempty" description:"Exact Markdown excerpt to replace. It must occur exactly once on the page."`
	Markdown     string `json:"markdown" description:"Replacement Markdown, or the Markdown to append when append is true."`
	Append       bool   `json:"append,omitempty" description:"Append a new Markdown paragraph to the end of this page. Leave old_text empty when appending."`
}

type knowledgeSearchHit struct {
	SpaceID string `json:"space_id"`
	PageID  string `json:"page_id"`
	Space   string `json:"space_name"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
	URL     string `json:"url"`
}

func (k *knowledgeSession) tools(access knowledgeAccess) []tool.Tool {
	if len(access.read) == 0 {
		return nil
	}
	tools := []tool.Tool{
		tool.Func(tool.Definition{Name: knowledgeSearchTool, Description: "Search the Clara knowledge spaces and pages selected for this turn. Returns page IDs, excerpts, and links. Read matching pages before relying on them.",
			Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, k.search),
		tool.Func(tool.Definition{Name: knowledgeReadPageTool, Description: "Read a page from the Clara knowledge sources selected for this turn. Returns bounded Markdown, revision, next offset and a source link.",
			Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, k.read),
	}
	if access.edit.PageID != "" {
		base := tool.Func(tool.Definition{Name: knowledgeEditPageTool, Description: "Apply the user's explicitly requested edit to the page bound to this chat. Read the current page first. Replace an exact unique excerpt or append Markdown. Refresh after a revision conflict.",
			Effects: []tool.Effect{tool.EffectWrite}}, func(context.Context, knowledgeEditInput) (tool.Result, error) { return tool.Result{}, nil })
		tools = append(tools, callTool{Tool: base, invoke: k.edit})
	}
	return tools
}

func (k *knowledgeSession) search(ctx context.Context, in knowledgeSearchInput) (tool.Result, error) {
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return tool.ErrorResult("请输入简短搜索词。"), nil
	}
	access, err := k.service.activeKnowledgeAccess(ctx, k.job)
	if err != nil {
		return tool.Result{}, err
	}
	var scopes []knowledge.Reference
	for _, ref := range access.read {
		if in.SpaceID == "" || in.SpaceID == ref.SpaceID {
			scopes = append(scopes, ref)
		}
	}
	if len(scopes) == 0 {
		return tool.ErrorResult(knowledgeUnavailable), nil
	}
	result, err := k.service.Knowledge.Search(ctx, k.job.account, scopes, query, in.Cursor, 8)
	if unavailableKnowledge(err) {
		return tool.ErrorResult(knowledgeUnavailable), nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	hits := make([]knowledgeSearchHit, 0, len(result.Hits))
	for _, hit := range result.Hits {
		page := hit.Page
		hits = append(hits, knowledgeSearchHit{SpaceID: page.SpaceID, PageID: page.ID, Space: hit.SpaceName, Title: page.Title,
			Snippet: hit.Snippet, URL: knowledgePageURL(page.SpaceID, page.ID)})
		scopes = append(scopes, knowledge.Reference{SpaceID: page.SpaceID, PageID: page.ID})
	}
	return k.transient(struct {
		Hits       []knowledgeSearchHit `json:"hits"`
		NextCursor string               `json:"next_cursor,omitempty"`
	}{hits, result.NextCursor}, scopes, nil)
}

func (k *knowledgeSession) read(ctx context.Context, in knowledgeReadInput) (tool.Result, error) {
	ref := knowledge.Reference{SpaceID: in.SpaceID, PageID: in.PageID}
	access, err := k.service.activeKnowledgeAccess(ctx, k.job)
	if err != nil {
		return tool.Result{}, err
	}
	if ref.PageID == "" || !access.canRead(ref) {
		return tool.ErrorResult(knowledgeUnavailable), nil
	}
	page, err := k.service.Knowledge.GetPage(ctx, k.job.account, ref.SpaceID, ref.PageID)
	if unavailableKnowledge(err) {
		return tool.ErrorResult(knowledgeUnavailable), nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	if in.Offset > 0 && in.Revision != page.Revision {
		return tool.ErrorResult("页面已更新，请从头重新读取。"), nil
	}
	if in.Offset < 0 || in.Offset > len(page.Markdown) || in.Offset < len(page.Markdown) && !utf8.RuneStart(page.Markdown[in.Offset]) {
		return tool.ErrorResult("无效的读取位置，请使用上次返回的 next_offset。"), nil
	}
	limit := 2 << 10
	if in.MaxBytes != 0 {
		limit = min(limit, max(4, in.MaxBytes))
	}
	end := min(len(page.Markdown), in.Offset+limit)
	for end < len(page.Markdown) && !utf8.RuneStart(page.Markdown[end]) {
		end--
	}
	result := struct {
		SpaceID    string `json:"space_id"`
		PageID     string `json:"page_id"`
		Title      string `json:"title"`
		URL        string `json:"url"`
		Revision   int64  `json:"revision"`
		Markdown   string `json:"markdown"`
		NextOffset int    `json:"next_offset,omitempty"`
	}{SpaceID: page.SpaceID, PageID: page.ID, Title: page.Title, URL: knowledgePageURL(page.SpaceID, page.ID),
		Revision: page.Revision, Markdown: page.Markdown[in.Offset:end]}
	if end < len(page.Markdown) {
		result.NextOffset = end
	}
	return k.transient(result, []knowledge.Reference{ref}, &knowledgeObservation{
		page: KnowledgeReference{SpaceID: page.SpaceID, PageID: page.ID}, revision: page.Revision,
	})
}

func knowledgePageURL(spaceID, pageID string) string {
	return "/spaces/" + spaceID + "/pages/" + pageID
}

func knowledgeEditID(turn, callID string) string {
	return fmt.Sprintf("agent-%x", sha256.Sum256([]byte(turn+"\x00"+callID)))
}

func knowledgeRevisionResult(revision int64) (tool.Result, error) {
	return resultJSON(struct {
		Revision int64 `json:"revision"`
	}{revision})
}

func (k *knowledgeSession) edit(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var in knowledgeEditInput
	if call.ID == "" || json.Unmarshal([]byte(call.Input), &in) != nil || in.BaseRevision == nil || *in.BaseRevision < 0 ||
		in.Append == (in.OldText != "") || in.Append && strings.TrimSpace(in.Markdown) == "" || !utf8.ValidString(in.Markdown) {
		return tool.ErrorResult("页面编辑参数无效。"), nil
	}
	access, err := k.service.activeKnowledgeAccess(ctx, k.job)
	if err != nil {
		return tool.Result{}, err
	}
	ref := access.edit
	if ref.PageID == "" {
		return tool.ErrorResult("本轮没有编辑当前页面的权限。"), nil
	}
	operation := knowledgeEditID(k.job.turn, call.ID)
	revision, found, err := k.service.Knowledge.PageSaveReceipt(ctx, k.job.account, ref.SpaceID, ref.PageID, operation)
	if unavailableKnowledge(err) {
		return tool.ErrorResult(knowledgeUnavailable), nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	if found {
		return knowledgeRevisionResult(revision)
	}
	k.mu.Lock()
	observed, readThisTurn := k.seen[ref]
	k.mu.Unlock()
	if !readThisTurn || observed != *in.BaseRevision {
		return tool.ErrorResult("请先读取当前页以获取最新版本。"), nil
	}
	page, err := k.service.Knowledge.GetPage(ctx, k.job.account, ref.SpaceID, ref.PageID)
	if unavailableKnowledge(err) {
		return tool.ErrorResult(knowledgeUnavailable), nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	if page.Revision != *in.BaseRevision {
		return tool.ErrorResult("页面已被更新，请重新读取后再应用修改。"), nil
	}
	var markdown string
	if in.Append {
		if strings.TrimSpace(page.Markdown) == "" {
			markdown = in.Markdown
		} else {
			markdown = strings.TrimRight(page.Markdown, "\n") + "\n\n" + in.Markdown
		}
	} else {
		if strings.Count(page.Markdown, in.OldText) != 1 {
			return tool.ErrorResult("目标文字必须只出现一次，请重新读取并选取更明确的片段。"), nil
		}
		markdown = strings.Replace(page.Markdown, in.OldText, in.Markdown, 1)
	}
	page, err = k.service.Knowledge.SavePage(ctx, k.job.account, ref.SpaceID, ref.PageID, knowledge.SavePageInput{
		BaseRevision: *in.BaseRevision, OperationID: operation, ClientID: k.job.turn, Markdown: markdown,
	})
	if errors.Is(err, knowledge.ErrConflict) {
		return tool.ErrorResult("页面已被更新，请重新读取后再应用修改。"), nil
	}
	if unavailableKnowledge(err) {
		return tool.ErrorResult(knowledgeUnavailable), nil
	}
	if err != nil {
		return tool.Result{}, err
	}
	return knowledgeRevisionResult(page.Revision)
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
	estimate, err := prompt.Measure(request.system, messages, tools)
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

func (k *knowledgeSession) expand(ctx context.Context, messages []model.Message, access knowledgeAccess, language model.LanguageModel, request requestPrompt) []model.Message {
	var out []model.Message
	k.mu.Lock()
	results := make(map[string]knowledgePayload, len(k.results))
	for key, value := range k.results {
		results[key] = value
	}
	k.mu.Unlock()
	var budget int
	if len(results) > 0 && len(access.read) > 0 {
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
			text := "此资料片段不可用，请在仍有权限时重新读取。"
			if item.text != "" && k.permitsExpansion(ctx, access, item.scope) {
				if len(item.text) <= budget {
					text = item.text
					budget -= len(text)
					if item.observed != nil {
						k.mu.Lock()
						revision, exists := k.seen[item.observed.page]
						if !exists || item.observed.revision > revision {
							k.seen[item.observed.page] = item.observed.revision
						}
						k.mu.Unlock()
					}
				} else {
					text = "此资料片段超出当前上下文预算，请缩小读取范围。"
				}
			}
			if parts == nil {
				parts = slices.Clone(messages[i].Content)
			}
			result.Output = model.ToolResultOutputContentText{Text: text}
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

func (k *knowledgeSession) permitsExpansion(ctx context.Context, access knowledgeAccess, scope []knowledge.Reference) bool {
	for _, ref := range scope {
		if !access.canRead(ref) || k.service.Knowledge.AuthorizeReference(ctx, k.service.DB.Client, k.job.account, ref.SpaceID, ref.PageID, false) != nil {
			return false
		}
	}
	return true
}

func isKnowledgeTool(name string) bool {
	return name == knowledgeSearchTool || name == knowledgeReadPageTool || name == knowledgeEditPageTool
}

func transcriptHasKnowledgeCalls(messages []model.Message) bool {
	for _, message := range messages {
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && isKnowledgeTool(call.ToolName) {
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

func redactKnowledgeCalls(messages []model.Message) []model.Message {
	var out []model.Message
	for i, message := range messages {
		var parts []model.MessagePart
		for n, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || !isKnowledgeTool(call.ToolName) || call.Input == "{}" {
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
