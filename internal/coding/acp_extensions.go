package coding

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"clara/internal/setting"
	session "clara/internal/store/code"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	acp "github.com/coder/acp-go-sdk"
)

func hasClaraExtension(c acp.ClientCapabilities) bool {
	switch v := c.Meta[wire.Capability].(type) {
	case float64:
		return v == wire.Version
	case int:
		return v == wire.Version
	}
	return false
}

func hasClaraPlanExtension(c acp.ClientCapabilities) bool {
	return hasClaraExtension(c) && c.Meta[wire.PlanCapability] == true
}

func (h Host) acpExtension(ctx context.Context, server *core.ACPServer, live *sync.Map, method string, data json.RawMessage) (any, error) {
	if !hasClaraExtension(server.ClientCapabilities()) || !strings.HasPrefix(method, wire.Prefix) {
		return nil, acp.NewMethodNotFound(method)
	}
	var req wire.Request
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, acp.NewInvalidParams("invalid extension request")
	}
	switch strings.TrimPrefix(method, wire.Prefix) {
	case "session/task_history":
		if value, ok := live.Load(req.SessionID); ok {
			return value.(*acpConversation).chat.Store.TaskHistory(ctx, req)
		}
		return session.TaskHistoryPage(ctx, h.Config.Home, req)
	case "session/history":
		result, err := h.acpHistory(ctx, req)
		if value, ok := live.Load(req.SessionID); ok && req.Before <= 0 {
			chat := value.(*acpConversation).chat
			if err != nil && chat.Store.TurnCount() == 0 {
				result, err = historyView(chat.Store.Meta(), nil, 0), nil
				result.ModelChanges = chat.Store.ModelChanges()
			}
			result.Pending = new(chat.Store.Meta().Pending())
			if turn := chat.Store.ActiveTurn(); turn != nil {
				if len(turn.Attachments) > 0 {
					result.ActiveImages = &wire.TurnImages{TurnID: turn.ID, Attachments: attachmentsView(turn.Attachments)}
				}
				for _, cell := range turn.Cells {
					if cell.Kind == "team" || cell.Kind == "runtime" {
						result.Activity = append(result.Activity, wire.Cell{Kind: cell.Kind, Text: cell.Text})
					}
				}
				if retry := chat.retrying.Load(); retry != nil {
					result.Activity = append(result.Activity, wire.Cell{Kind: "model.retry", Text: jsonText(map[string]int64{
						"attempt": int64(retry.Attempt), "limit": int64(retry.Limit), "delay_ms": retry.DelayMS,
					})})
				}
			}
			if chat.compacting.Load() {
				result.Activity = append(result.Activity, wire.Cell{Kind: "context.compact"})
			} else if chat.joining.Load() {
				result.Activity = append(result.Activity, wire.Cell{Kind: "task.wait"})
			}
		}
		if server.ClientCapabilities().Meta[wire.PendingCapability] != true {
			result.Pending = nil
		}
		return result, err
	case "session/skill_draft", "session/save_skill", "session/skill_enabled":
		if server.ClientCapabilities().Meta[wire.SkillDraftCapability] != true {
			return nil, acp.NewMethodNotFound(method)
		}
		value, ok := live.Load(req.SessionID)
		if !ok {
			return nil, acpSessionNotFound()
		}
		chat := value.(*acpConversation).chat
		switch method {
		case wire.Prefix + "session/skill_draft":
			return chat.DraftSkill(ctx, req.TurnIDs)
		case wire.Prefix + "session/save_skill":
			if req.SkillDraft == nil {
				return nil, acp.NewInvalidParams("skillDraft is required")
			}
			return chat.SaveSkillDraft(ctx, *req.SkillDraft)
		case wire.Prefix + "session/skill_enabled":
			if req.Enabled == nil {
				return nil, acp.NewInvalidParams("enabled is required")
			}
			return struct{}{}, chat.SetSavedSkillEnabled(ctx, req.Path, req.RequestID, *req.Enabled)
		}
	case "session/plan_mode", "session/discard_plan":
		if !hasClaraPlanExtension(server.ClientCapabilities()) {
			return nil, acp.NewMethodNotFound(method)
		}
		value, ok := live.Load(req.SessionID)
		if !ok {
			return nil, acpSessionNotFound()
		}
		entry := value.(*acpConversation)
		if method == wire.Prefix+"session/discard_plan" {
			return struct{}{}, entry.chat.DiscardPlan(req.RunID)
		}
		if req.PlanMode == nil {
			return nil, acp.NewInvalidParams("planMode is required")
		}
		return struct{}{}, entry.setPlanMode(*req.PlanMode)
	case "session/search", "session/message", "session/context", "session/fold":
		originals := server.ClientCapabilities().Meta[wire.MessageCapability] == true
		if method == wire.Prefix+"session/message" && !originals {
			return nil, acp.NewMethodNotFound(method)
		}
		value, ok := live.Load(req.SessionID)
		if !ok {
			return nil, acpSessionNotFound()
		}
		entry := value.(*acpConversation)
		switch method {
		case wire.Prefix + "session/message":
			return entry.chat.ReadMessages(ctx, req.Message)
		case wire.Prefix + "session/search":
			return entry.chat.acpSearch(ctx, req.Search, originals)
		case wire.Prefix + "session/context":
			mode := entry.currentMode()
			inspectMode := prompt.Execute
			if mode == "plan" {
				inspectMode = prompt.Plan
			}
			return entry.chat.InspectContext(ctx, inspectMode, mode == "review")
		case wire.Prefix + "session/fold":
			return struct{}{}, entry.chat.Fold(ctx)
		}
	case "session/steer":
		value, ok := live.Load(req.SessionID)
		if !ok {
			return nil, acpSessionNotFound()
		}
		chat := value.(*acpConversation).chat
		run := chat.Session.Active()
		if run == nil || (req.RunID != "" && req.RunID != run.ID) {
			return nil, acp.NewInvalidParams("turn is no longer active")
		}
		if req.Question != nil && server.ClientCapabilities().Meta[wire.QuestionCapability] == true {
			pending, err := questionSubmission(chat.Store, *req.Question)
			if err != nil {
				return nil, err
			}
			if len(req.Question.Answers) == 0 {
				return true, chat.Store.SkipQuestions(pending.ID)
			}
			if pending.Sync {
				return nil, acp.NewInvalidParams("send a new prompt after the current turn ends")
			}
			if err = run.Steer(pending.Answer(req.Question.Answers)); err != nil {
				return nil, err
			}
			return true, nil
		}
		if strings.TrimSpace(req.Text) == "" && len(req.Attachments) == 0 {
			return nil, acp.NewInvalidParams("invalid steering input")
		}
		config := chat.CurrentConfig()
		files, err := AttachmentFiles(config.Home, attachmentRefs(req.Attachments), config.Images)
		if err != nil {
			return nil, err
		}
		return chat.QueueFiles(ctx, run, req.Text, false, files)
	case "session/attachment":
		var turn *session.Turn
		if value, ok := live.Load(req.SessionID); ok {
			turn = value.(*acpConversation).chat.Store.ActiveTurn()
		}
		if turn == nil || turn.ID != req.RunID {
			var err error
			turn, err = session.HistoryTurn(ctx, h.Config.Home, req.SessionID, req.RunID)
			if err != nil {
				return nil, err
			}
		}
		return h.acpReadImage(req, turn)
	case "attachment/read":
		return h.acpReadImage(req, nil)
	case "config/save":
		value, ok := live.Load(req.SessionID)
		if !ok {
			return nil, acpSessionNotFound()
		}
		chat := value.(*acpConversation).chat
		chat.startMu.Lock()
		defer chat.startMu.Unlock()
		config := chat.CurrentConfig()
		selection := sessionView(chat.Store.Meta()).Selection
		if err := config.SaveSelection(ctx, selection); err != nil {
			return nil, errors.New(config.Redact(err.Error()))
		}
		return selection, nil
	case "config/get":
		if value, ok := live.Load(req.SessionID); ok {
			chat := value.(*acpConversation).chat
			chat.startMu.Lock()
			defer chat.startMu.Unlock()
			config := chat.CurrentConfig()
			if chat.Session.Active() != nil {
				var err error
				config, err = config.RefreshCloud(ctx)
				if err != nil {
					return nil, err
				}
			} else {
				if err := chat.refreshCloud(ctx); err != nil {
					return nil, err
				}
				config = chat.CurrentConfig()
			}
			return optionsView(config, sessionView(chat.Store.Meta()).Selection, false), nil
		}
	case "project/resolve", "config/setup", "attachment/import", "git/diff":
	default:
		return nil, acp.NewMethodNotFound(method)
	}
	if !filepath.IsAbs(req.Cwd) {
		return nil, acp.NewInvalidParams("workspace path must be absolute")
	}
	workspace, err := ResolveWorkspace(req.Cwd)
	if err != nil {
		return nil, err
	}
	switch method {
	case wire.Prefix + "project/resolve":
		return wire.Workspace{Root: workspace.Root, Cwd: workspace.Cwd, Branch: workspace.Branch(ctx), Git: workspace.Git}, nil
	case wire.Prefix + "git/diff":
		text, more, err := workspace.DiffPage(ctx, req.Kind, req.Offset)
		next := -1
		if more {
			next = req.Offset + len(text)
		}
		return wire.DiffPage{Text: text, Next: next}, err
	}
	config, err := h.Config.Reload(ctx, workspace.Cwd, workspace.Root)
	if err != nil {
		return nil, err
	}
	switch method {
	case wire.Prefix + "config/get":
		var selection wire.Selection
		if req.SessionID != "" {
			meta, _, _, err := session.HistoryPage(ctx, config.Home, req.SessionID, 0)
			if err == nil {
				selection = meta.Selection()
			}
		}
		config, err = config.ForSession(ctx, selection, true)
		if err != nil {
			return nil, err
		}
		if selection.Cloud {
			selection.Provider = config.CloudProvider
		}
		return optionsView(config, selection, h.Models == nil && config.NeedsSetup()), nil
	case wire.Prefix + "config/setup":
		next, err := config.SaveInitial(ctx, setting.InitialConfig(req.Setup))
		if err != nil {
			return nil, errors.New(config.Redact(err.Error()))
		}
		return optionsView(next, wire.Selection{}, false), nil
	case wire.Prefix + "attachment/import":
		a, err := LoadAttachment(ctx, config.Home, workspace.Cwd, req.Path, config.Images)
		return attachmentView(a), err
	}
	return nil, acp.NewMethodNotFound(method)
}

func attachmentRefs(items []wire.Attachment) []session.Attachment {
	out := make([]session.Attachment, 0, len(items))
	for _, a := range items {
		out = append(out, session.Attachment{Hash: a.Hash, Filename: a.Filename, MediaType: a.MediaType})
	}
	return out
}

func (e *acpConversation) preparePrompt(ctx context.Context, req acp.PromptRequest, messages []model.Message, extended bool) ([]model.Message, error) {
	if _, tracked := session.PlanExecutionFrom(ctx); tracked {
		return nil, nil
	}
	if extended {
		names, _ := req.Meta[wire.ImageFilenames].([]any)
		for i, block := range req.Prompt {
			switch {
			case block.Image != nil:
				name, _ := block.Image.Meta[wire.Namespace+"filename"].(string)
				if len(names) > 0 {
					if name == "" {
						name, _ = names[0].(string)
					}
					names = names[1:]
				}
				if name != "" && len(name) <= 255 {
					part, ok := model.AsMessagePart[model.FilePart](messages[0].Content[i])
					if ok {
						part.Filename = filepath.Base(name)
						messages[0].Content[i] = part
					}
				}
			case block.ResourceLink != nil:
				link := block.ResourceLink
				hash, ok := strings.CutPrefix(link.Uri, "clara-attachment:")
				if !ok || link.Meta[wire.Namespace+"attachment"] != true || link.MimeType == nil {
					continue
				}
				file, err := (session.Attachment{Hash: hash, Filename: filepath.Base(link.Name), MediaType: *link.MimeType}).File(e.chat.Host.Config.Home)
				if err != nil {
					return nil, err
				}
				messages[0].Content[i] = file
			}
		}
	}
	return e.chat.PrepareImages(ctx, messages)
}

func (e *acpConversation) configurePrompt(ctx context.Context, req acp.PromptRequest, extended bool) (context.Context, core.AgentStreamCall, error) {
	approval, approve := req.Meta[wire.ApprovePlan]
	continuation, resume := req.Meta[wire.ResumePlan]
	if extended && (approve || resume) {
		value := approval
		if resume {
			value = continuation
		}
		id, ok := value.(string)
		if approve && resume || !ok || id == "" {
			return ctx, core.AgentStreamCall{}, acp.NewInvalidParams("an approval or a continuation requires one plan ID")
		}
		execution, err := planExecution(ctx, e.chat.Store, id, approve)
		if err != nil {
			return ctx, core.AgentStreamCall{}, acp.NewInvalidParams("the selected plan is no longer available")
		}
		if mode, ok := req.Meta[wire.PlanModeAfterApproval].(bool); approve && ok {
			execution.ModeAfterApproval = new(mode)
		}
		return session.WithPlanExecution(ctx, execution.PlanExecution), e.chat.planCall(execution), nil
	}
	mode := e.currentMode()
	if mode == "plan" {
		return session.WithPlanning(ctx), e.chat.Call(prompt.Plan, false), nil
	}
	return ctx, e.chat.Call(prompt.Execute, mode == "review"), nil
}

// Keep version 1 search responses unchanged for clients without message history.
func (c *Conversation) acpSearch(ctx context.Context, query wire.SearchQuery, originals bool) (any, error) {
	if originals {
		return c.Search(ctx, query)
	}
	query.Occurrences, query.After = false, nil
	page, err := c.Search(ctx, query)
	if err != nil {
		return nil, err
	}
	type match struct {
		SessionID string `json:"sessionId"`
		TurnID    string `json:"turnId"`
		Role      string `json:"role"`
		Snippet   string `json:"snippet"`
	}
	matches := make([]match, len(page.Matches))
	for i, hit := range page.Matches {
		matches[i] = match{hit.SessionID, hit.TurnID, hit.Role, hit.Snippet}
	}
	return struct {
		Matches []match            `json:"matches"`
		Next    *wire.SearchCursor `json:"next,omitempty"`
	}{matches, page.Next}, nil
}
