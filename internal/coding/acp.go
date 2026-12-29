package coding

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/mcp"
	acpsdk "github.com/coder/acp-go-sdk"

	"clara/internal/deviceagent"
	"clara/internal/setting"
	session "clara/internal/store/code"
)

func (h Host) ServeACP(ctx context.Context, input io.Reader, output io.Writer, version string) error {
	var server *core.ACPServer
	var live sync.Map
	var err error
	h.listModels = true
	config := core.ACPServerConfig{
		Name: "clara-code", Version: version, LoadSession: true, Images: true, MCPHTTP: true,
		Meta: map[string]any{
			wire.Capability: wire.Version, wire.ExecutionCapability: true, wire.PlanCapability: true, wire.RuntimeCapability: true,
			wire.QuestionCapability: true, wire.MessageCapability: true, wire.PendingCapability: true,
			wire.PromptSuggestionsCapability: true, wire.PromptSuggestionPending: true,
		},
		Extension: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			return h.acpExtension(ctx, server, &live, method, params)
		},
		Open: func(ctx context.Context, id, cwd string, servers []acpsdk.McpServer) (core.ACPBinding, error) {
			return h.openACP(ctx, id, cwd, servers, false, server, &live)
		},
		List: func(ctx context.Context, req acpsdk.ListSessionsRequest) (acpsdk.ListSessionsResponse, error) {
			client := server.ClientCapabilities()
			return h.listACP(ctx, req, hasClaraExtension(client) && client.Meta[wire.PendingCapability] == true)
		},
		Resume: func(ctx context.Context, req acpsdk.ResumeSessionRequest) (core.ACPBinding, acpsdk.ResumeSessionResponse, error) {
			binding, err := h.openACP(ctx, string(req.SessionId), req.Cwd, req.McpServers, true, server, &live)
			return binding, acpsdk.ResumeSessionResponse{}, err
		},
	}
	if !h.Config.Options.SkipCloud && h.Config.Home != "" {
		config.AuthMethods = []acpsdk.AuthMethod{{Agent: &acpsdk.AuthMethodAgent{Id: setting.CloudProviderID, Name: "Clara Cloud"}}}
		config.Authenticate = func(ctx context.Context, req acpsdk.AuthenticateRequest) (acpsdk.AuthenticateResponse, error) {
			if req.MethodId != setting.CloudProviderID {
				return acpsdk.AuthenticateResponse{}, acpsdk.NewInvalidParams("unknown authentication method")
			}
			instance, _ := req.Meta[wire.Namespace+"instance"].(string)
			login, err := deviceagent.Login(ctx, h.Config.Home, instance, func(address string) {
				slog.Info("Open this link to sign in to Clara Cloud", "url", address)
			})
			if err != nil {
				return acpsdk.AuthenticateResponse{}, err
			}
			refreshed, catalogErr := refreshACPSessions(ctx, &live)
			if !refreshed {
				_, catalogErr = setting.FetchCloudCatalog(ctx, h.Config.Home, login)
			}
			var response acpsdk.AuthenticateResponse
			if catalogErr != nil {
				current, readErr := deviceagent.ReadSession(h.Config.Home)
				if ctx.Err() != nil || readErr != nil || current != login || errors.Is(catalogErr, setting.ErrCloudLogin) {
					return response, catalogErr
				}
				response.Meta = map[string]any{wire.Namespace + "cloudError": catalogErr.Error()}
			}
			return response, nil
		}
		config.Logout = func(ctx context.Context, _ acpsdk.LogoutRequest) (acpsdk.LogoutResponse, error) {
			err := deviceagent.Logout(ctx, h.Config.Home)
			refreshACPSessions(ctx, &live)
			return acpsdk.LogoutResponse{}, err
		}
	}
	server, err = core.NewACPServer(config)
	if err != nil {
		return err
	}
	return server.Serve(ctx, input, scopedACPOutput{output})
}

func refreshACPSessions(ctx context.Context, live *sync.Map) (bool, error) {
	refreshed := false
	var catalogErr error
	live.Range(func(_, value any) bool {
		chat := value.(*acpConversation).chat
		if chat.RefreshCloud(ctx) == nil {
			refreshed = true
			if err := chat.CurrentConfig().CloudError; err != nil {
				catalogErr = err
			}
		}
		return true
	})
	return refreshed, catalogErr
}

func (h Host) openACP(ctx context.Context, id, cwd string, servers []acpsdk.McpServer, resume bool, server *core.ACPServer, live *sync.Map) (core.ACPBinding, error) {
	if !filepath.IsAbs(cwd) {
		return core.ACPBinding{}, acpsdk.NewInvalidParams("ACP cwd must be absolute")
	}
	workspace, err := ResolveWorkspace(cwd)
	if err != nil {
		if resume && errors.Is(err, os.ErrNotExist) {
			return core.ACPBinding{}, acpSessionNotFound()
		}
		return core.ACPBinding{}, err
	}
	var store *session.Store
	if id == "" {
		store = session.NewDraft(h.Config.Home, session.Meta{Project: workspace.Root, Cwd: workspace.Cwd})
	} else {
		store, err = session.Open(h.Config.Home, id, workspace.Root)
		if err != nil {
			if resume && (errors.Is(err, os.ErrNotExist) || errors.Is(err, session.ErrProjectMismatch) ||
				errors.Is(err, session.ErrInvalidID)) {
				return core.ACPBinding{}, acpSessionNotFound()
			}
			return core.ACPBinding{}, err
		}
		meta := store.Meta()
		saved, err := ResolveWorkspace(meta.Cwd)
		if err != nil || saved.Root != meta.Project || (resume && saved.Cwd != workspace.Cwd) {
			closeErr := store.Close()
			if resume {
				if closeErr != nil {
					return core.ACPBinding{}, closeErr
				}
				return core.ACPBinding{}, acpSessionNotFound()
			}
			return core.ACPBinding{}, errors.Join(err, errors.New("the session's project directory changed"), closeErr)
		}
		workspace = saved
	}
	extra, err := acpServers(servers, workspace.Cwd)
	if err != nil {
		return core.ACPBinding{}, errors.Join(err, store.Close())
	}
	client := server.ClientCapabilities()
	conversation, err := h.Open(ctx, workspace, store, extra)
	if err != nil {
		if errors.Is(err, setting.ErrCloudLogin) {
			return core.ACPBinding{}, acpsdk.NewAuthRequired(nil)
		}
		return core.ACPBinding{}, errors.New(h.Config.Redact(err.Error()))
	}
	planExtension := hasClaraPlanExtension(client)
	suggestions := hasClaraExtension(client) && client.Meta[wire.PromptSuggestionsCapability] == true
	reportPending := client.Meta[wire.PromptSuggestionPending] == true
	if id == "" && !planExtension {
		if err := conversation.SetPlanMode(false); err != nil {
			return core.ACPBinding{}, errors.Join(err, conversation.Close())
		}
	}
	id = conversation.Session.ID()
	entry := &acpConversation{chat: conversation, mode: "agent", planExtension: planExtension}
	live.Store(id, entry)
	questions := acpQuestions{server: server, sid: acpsdk.SessionId(id), form: client.Elicitation != nil && client.Elicitation.Form != nil, rich: hasClaraExtension(client) && client.Meta[wire.QuestionCapability] == true, entry: entry}
	return core.ACPBinding{
		Session: conversation.Session, Replay: questions.replay,
		PreparePrompt: func(ctx context.Context, req acpsdk.PromptRequest, messages []model.Message) ([]model.Message, error) {
			return entry.preparePrompt(ctx, req, messages, hasClaraExtension(client))
		},
		Close: func(context.Context) error {
			live.CompareAndDelete(id, entry)
			return conversation.Close()
		},
		ConfigOptions: entry.options,
		CanClose: func(ctx context.Context, req acpsdk.CloseSessionRequest) error {
			if req.Meta[wire.Namespace+"idleOnly"] != true || !hasClaraExtension(client) {
				return nil
			}
			if conversation.Session.Active() != nil {
				return errors.New("session still has a running turn")
			}
			if _, err := conversation.TerminalManager.Action(ctx, "view/acp", true, []byte(`{"op":"list"}`)); err != nil {
				return err
			}
			if conversation.TerminalManager.RunningWindows() > 0 {
				return errors.New("session still has a running terminal")
			}
			tasks, err := conversation.backend.List(ctx)
			if err != nil {
				return err
			}
			for _, task := range tasks {
				if task.Status == "starting" || task.Status == "running" {
					return errors.New("session still has a running task")
				}
			}
			return nil
		},
		SetOption: entry.setOption,
		Cancel:    conversation.CancelSuggestion,
		PromptMeta: func(run *core.Run) map[string]any {
			if !hasClaraExtension(client) {
				return nil
			}
			meta := map[string]any{wire.Namespace + "runId": run.ID}
			if !suggestions {
				return meta
			}
			started := conversation.Suggest(run, func(ctx context.Context, text string) {
				if current, ok := live.Load(id); !ok || current != entry || text == "" && !reportPending {
					return
				}
				update := &acpsdk.SessionSessionInfoUpdate{Meta: map[string]any{wire.Namespace + "runId": run.ID}}
				if text != "" {
					update.Meta[wire.PromptSuggestionKey] = text
				}
				if reportPending {
					update.Meta[wire.PromptSuggestionPending] = false
				}
				_ = server.SendUpdate(ctx, acpsdk.SessionId(id), acpsdk.SessionUpdate{SessionInfoUpdate: update})
			})
			if reportPending && started {
				meta[wire.PromptSuggestionPending] = true
			}
			return meta
		},
		ToolMeta: func(call model.ToolCallContent) map[string]any {
			if !hasClaraExtension(client) {
				return nil
			}
			activity := session.NewToolActivity(call, time.Now())
			meta := map[string]any{wire.Namespace + "title": activity.Title, wire.Namespace + "detail": activity.Detail}
			if client.Meta[wire.ExecutionCapability] == true {
				meta[wire.Namespace+"parentToolCallId"] = call.ParentToolCallID
				meta[wire.Namespace+"scriptId"] = call.ScriptID
				meta[wire.Namespace+"toolGroup"] = activity.Group
				meta[wire.Namespace+"expandSteps"] = h.Config.TUI.ExpandSteps
				if run := conversation.Session.Active(); run != nil {
					meta[wire.Namespace+"runId"] = run.ID
				}
			}
			return meta
		},
		ToolOutputMeta: func(_ string, offset, next int64) map[string]any {
			if !hasClaraExtension(client) || client.Meta[wire.ExecutionCapability] != true {
				return nil
			}
			return map[string]any{wire.Namespace + "offset": offset, wire.Namespace + "nextOffset": next}
		},
		ToolResultMeta: func(result model.ToolResultContent) map[string]any {
			if !hasClaraExtension(client) || client.Meta[wire.ExecutionCapability] != true {
				return nil
			}
			meta := map[string]any{wire.Namespace + "expandSteps": false}
			if detail := tool.ShellOutputDetails(result.ClientMetadata); detail != nil {
				meta[wire.Namespace+"outputBytes"] = detail.Bytes
				meta[wire.Namespace+"incomplete"] = detail.Incomplete
				meta[wire.Namespace+"exitCode"] = detail.ExitCode
				meta[wire.Namespace+"saveError"] = detail.SaveError
				meta[wire.Namespace+"streamError"] = detail.StreamError
			} else if result.ToolName == "codemode" {
				detail := core.ScriptDetails(result.ClientMetadata)
				if detail.OutputRef == "" && !detail.OutputIncomplete {
					detail.OutputBytes = int64(len(scriptText(result)))
				}
				meta[wire.Namespace+"outputBytes"] = detail.OutputBytes
				meta[wire.Namespace+"incomplete"] = detail.OutputIncomplete
			}
			return meta
		},
		Start: func(ctx context.Context, call core.AgentStreamCall) (*core.Run, error) {
			conversation.startMu.Lock()
			defer conversation.startMu.Unlock()
			if _, tracked := session.PlanExecutionFrom(ctx); tracked && conversation.Session.Active() == nil {
				if err := conversation.compactRunHistory(ctx, prompt.Execute); err != nil {
					return nil, err
				}
			}
			run, err := conversation.startRun(ctx, call, suggestions)
			if err == nil && hasClaraExtension(client) {
				if change, ok := store.ModelChangeForRun(run.ID); ok {
					update := &acpsdk.SessionSessionInfoUpdate{Meta: map[string]any{wire.ModelChangeKey: change}}
					_ = server.SendUpdate(ctx, acpsdk.SessionId(id), acpsdk.SessionUpdate{SessionInfoUpdate: update})
				}
			}
			if err == nil && len(call.Messages) == 1 && call.Messages[0].Metadata != nil && call.Messages[0].Metadata.QuestionID != "" {
				display := tool.ParseQuestionReplies(session.Text(call.Messages[0])).Display()
				_ = server.SendUpdate(ctx, acpsdk.SessionId(id), acpsdk.UpdateUserMessageText(display))
			}
			return run, err
		},
		Plan: func(ctx context.Context) []acpsdk.PlanEntry {
			var state tool.PlanState
			if execution, tracked := session.PlanExecutionFrom(ctx); tracked {
				_, state, _ = conversation.Store.TrackedPlan(execution.Plan.ID)
			} else {
				var err error
				state, err = conversation.plan.GetPlan(ctx)
				if err != nil {
					return nil
				}
			}
			entries := make([]acpsdk.PlanEntry, 0, len(state.Steps))
			for _, step := range state.Steps {
				status := acpsdk.PlanEntryStatus(step.Status)
				entries = append(entries, acpsdk.PlanEntry{Content: step.Step, Status: status, Priority: acpsdk.PlanEntryPriorityMedium})
			}
			return entries
		},
		ConfigurePrompt: func(ctx context.Context, req acpsdk.PromptRequest) (context.Context, core.AgentStreamCall, error) {
			return questions.configure(ctx, req, planExtension)
		},
		MatchCwd: func(path string) bool {
			if !filepath.IsAbs(path) {
				return false
			}
			current, err := ResolveWorkspace(path)
			return err == nil && current.Cwd == workspace.Cwd && current.Root == workspace.Root
		},
	}, nil
}

func acpSessionNotFound() error {
	return &acpsdk.RequestError{Code: -32002, Message: "session not found"}
}

type acpListCursor struct {
	Scope   string
	ID      string
	Updated string
}

func (h Host) listACP(ctx context.Context, req acpsdk.ListSessionsRequest, pending bool) (acpsdk.ListSessionsResponse, error) {
	response := acpsdk.ListSessionsResponse{Sessions: []acpsdk.SessionInfo{}}
	var cwd string
	if req.Cwd != nil {
		if !filepath.IsAbs(*req.Cwd) {
			return response, acpsdk.NewInvalidParams("ACP cwd must be absolute")
		}
		cwd = filepath.Clean(*req.Cwd)
		if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
			cwd = resolved
		}
	}
	scope := sha256.Sum256([]byte(h.Config.Home + "\x00" + cwd))
	token := acpListCursor{Scope: base64.RawURLEncoding.EncodeToString(scope[:])}
	var after *session.Meta
	if req.Cursor != nil {
		var cursor acpListCursor
		if len(*req.Cursor) > 512 {
			return response, acpsdk.NewInvalidParams("invalid session list cursor")
		}
		raw, err := base64.RawURLEncoding.DecodeString(*req.Cursor)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.Scope != token.Scope || !session.ValidID(cursor.ID) {
			return response, acpsdk.NewInvalidParams("invalid session list cursor")
		}
		updated, err := time.Parse(time.RFC3339Nano, cursor.Updated)
		if err != nil {
			return response, acpsdk.NewInvalidParams("invalid session list cursor")
		}
		after = &session.Meta{ID: cursor.ID, Updated: updated}
	}
	items, err := session.ListPage(ctx, h.Config.Home, cwd, after)
	if err != nil {
		return response, err
	}
	const maxPageBytes = 512 << 10
	pageBytes := 0
	for _, item := range items {
		info := acpsdk.SessionInfo{SessionId: acpsdk.SessionId(item.ID), Cwd: item.Cwd}
		if pending {
			info.Meta = map[string]any{wire.PendingCapability: item.Pending()}
		}
		if strings.TrimSpace(item.FirstPrompt) != "" {
			info.Title = &item.FirstPrompt
		}
		if !item.Updated.IsZero() {
			updated := item.Updated.Format(time.RFC3339Nano)
			info.UpdatedAt = &updated
		}
		raw, err := json.Marshal(info)
		if err != nil {
			return response, err
		}
		if len(response.Sessions) == session.SessionPageSize || len(response.Sessions) > 0 && pageBytes+len(raw)+1 > maxPageBytes {
			raw, err := json.Marshal(token)
			if err != nil {
				return response, err
			}
			next := base64.RawURLEncoding.EncodeToString(raw)
			response.NextCursor = &next
			break
		}
		response.Sessions = append(response.Sessions, info)
		pageBytes += len(raw) + 1
		token.ID, token.Updated = item.ID, item.Updated.Format(time.RFC3339Nano)
	}
	return response, nil
}

func acpServers(servers []acpsdk.McpServer, cwd string) ([]mcp.ServerConfig, error) {
	out := make([]mcp.ServerConfig, 0, len(servers))
	for _, item := range servers {
		switch {
		case item.Stdio != nil:
			env := make(map[string]string, len(item.Stdio.Env))
			for _, setting := range item.Stdio.Env {
				env[setting.Name] = setting.Value
			}
			out = append(out, mcp.ServerConfig{Name: item.Stdio.Name, Command: item.Stdio.Command,
				Args: item.Stdio.Args, Env: env, Cwd: cwd, Required: true})
		case item.Http != nil:
			headers := make(map[string]string, len(item.Http.Headers))
			for _, header := range item.Http.Headers {
				headers[header.Name] = header.Value
			}
			out = append(out, mcp.ServerConfig{Name: item.Http.Name, URL: item.Http.Url, Headers: headers, Required: true})
		default:
			return nil, errors.New("ACP MCP server must use stdio or Streamable HTTP")
		}
	}
	return out, nil
}
