package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync/atomic"
	"time"

	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/relay"
	"clara-code/pkg/core"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
)

type job struct {
	turn, conversation, account, title, kind, cwd string
	modelAlias, effort                            string
	plan                                          bool
}

type checkpoint struct {
	StagedFinal bool
	History     []model.Message
	Staged      []model.Message
	Results     map[string]model.Message
	Effects     map[string]bool
	Final       string
	Complete    bool
}

func (s *Service) run(ctx context.Context, j job) error {
	state, err := s.begin(ctx, j)
	if err != nil {
		return err
	}
	if state == nil {
		return nil
	}
	if state.recoverPending() {
		return s.finish(ctx, j, state, "interrupted", "有操作已开始，但结果尚未确认。请核对设备或渠道状态，再发送新消息继续。")
	}
	if err := s.save(ctx, j, state); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		input, err := s.receive(ctx, j, state)
		if err != nil {
			return err
		}
		if len(input) == 0 && state.Complete {
			finished, err := s.complete(ctx, j, state)
			if err != nil || finished {
				return err
			}
			continue
		}
		language, modelErr := s.languageModel(ctx, j.account, j.modelAlias, j.effort)
		if language == nil || modelErr != nil {
			detail := "尚未配置模型。"
			if errors.Is(modelErr, relay.ErrModel) {
				detail = modelErr.Error()
			}
			return s.finish(ctx, j, state, "failed", detail)
		}
		if err := s.stream(ctx, j, state, language); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if state.recoverPending() {
				return s.finish(ctx, j, state, "interrupted", "有操作结果未知。请核对状态，再发送新消息继续。")
			}
			if errors.Is(err, ErrTokenQuota) {
				return s.finish(ctx, j, state, "failed", ErrTokenQuota.Error())
			}
			s.Log.Warn("model or checkpoint failed", "turn", j.turn, "error_type", fmt.Sprintf("%T", err))
			return s.finish(ctx, j, state, "failed", "运行未完成。请检查模型或服务状态后重试。")
		}
		state.Complete = true
		if err := s.save(ctx, j, state); err != nil {
			return err
		}
	}
}

func (s *Service) begin(ctx context.Context, j job) (*checkpoint, error) {
	state := &checkpoint{}
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var status string
		var blocked bool
		var floor int64
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT t.state,t.checkpoint,c.paused OR EXISTS
		(SELECT 1 FROM turns pending WHERE pending.conversation_id=c.id AND pending.state='interrupted' AND pending.acknowledged=0),
		c.context_floor FROM turns t JOIN conversations c ON c.id=t.conversation_id WHERE t.id=?`, j.turn).Scan(&status, &raw, &blocked, &floor)
		if err != nil {
			return err
		}
		if blocked || (status != "queued" && status != "running") {
			state = nil
			return nil
		}
		if len(raw) != 0 {
			if err := json.Unmarshal(raw, state); err != nil {
				return err
			}
		} else {
			err := tx.QueryRowContext(ctx, `SELECT checkpoint FROM turns WHERE conversation_id=? AND id<>? AND checkpoint IS NOT NULL
			AND rowid>? AND state NOT IN ('queued','running') ORDER BY rowid DESC LIMIT 1`, j.conversation, j.turn, floor).Scan(&raw)
			if err == nil {
				var prior checkpoint
				if err := json.Unmarshal(raw, &prior); err != nil {
					return err
				}
				prior.recoverPending()
				state.History = prior.History
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			} else {
				if err := tx.QueryRowContext(ctx, "SELECT seed FROM conversations WHERE id=?", j.conversation).Scan(&raw); err != nil {
					return err
				}
				if len(raw) > 0 {
					if err := json.Unmarshal(raw, &state.History); err != nil {
						return err
					}
				}
			}
		}
		if status == "running" {
			return insertEvent(ctx, tx, j.conversation, j.turn, "resume", "已从检查点接续")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE turns SET state='running' WHERE id=?", j.turn); err != nil {
			return err
		}
		return insertEvent(ctx, tx, j.conversation, j.turn, "state", "running")
	})
	return state, err
}

func (state *checkpoint) recoverPending() bool {
	var toolResults model.Message
	toolResults.Role = model.MessageRoleTool
	unknown, hasCalls := false, false
	for _, message := range state.Staged {
		for _, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ProviderExecuted {
				continue
			}
			hasCalls = true
			if result, exists := state.Results[call.ToolCallID]; exists {
				toolResults.Content = append(toolResults.Content, result.Content...)
				continue
			}
			detail := "tool was not dispatched before interruption"
			if state.Effects[call.ToolCallID] {
				unknown = true
				detail = "tool execution outcome is unknown; verify externally and wait for explicit user confirmation before retrying"
			}
			toolResults.Content = append(toolResults.Content, model.ToolResultPart{ToolCallID: call.ToolCallID,
				Output: model.ToolResultOutputContentError{Error: errors.New(detail)}})
		}
	}
	if hasCalls && (len(state.Results) > 0 || unknown) {
		state.History = append(state.History, state.Staged...)
		state.History = append(state.History, toolResults)
	} else if len(state.Staged) > 0 && !hasCalls && state.StagedFinal {
		state.Final = ""
		// The model finished a text-only step before the step checkpoint.
		for _, message := range state.Staged {
			for _, part := range message.Content {
				if text, ok := model.AsMessagePart[model.TextPart](part); ok {
					state.Final += text.Text
				}
			}
		}
		if state.Final != "" {
			state.History = append(state.History, state.Staged...)
			state.Complete = true
		}
	}
	state.Staged, state.Results, state.Effects, state.StagedFinal = nil, nil, nil, false
	return unknown
}

func writeCheckpoint(ctx context.Context, connection executor, turn string, state *checkpoint) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(raw) > core.MaxStateBytes {
		return fmt.Errorf("agent context limit exceeded")
	}
	result, err := connection.ExecContext(ctx, "UPDATE turns SET checkpoint=? WHERE id=? AND state='running'", raw, turn)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return context.Canceled
	}
	return err
}

func (s *Service) save(ctx context.Context, j job, state *checkpoint) error {
	return writeCheckpoint(ctx, s.DB, j.turn, state)
}

func withAttachments(body, raw string) (string, error) {
	var files []MessageAttachment
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return "", err
	}
	for _, file := range files {
		body += "\nAttachment: " + (agentfs.Target{Scheme: "local", Path: file.Path}).String()
	}
	return body, nil
}

func (s *Service) receive(ctx context.Context, j job, state *checkpoint) ([]model.Message, error) {
	var input []model.Message
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT m.id,m.role,m.body,m.reply_to,coalesce(r.body,''),m.attachments FROM turn_inputs i
		JOIN messages m ON m.id=i.message_id LEFT JOIN messages r ON r.id=m.reply_to
		WHERE i.turn_id=? AND i.delivered=0 ORDER BY m.sequence`, j.turn)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id, role, body, reply, quote, rawFiles string
			if err := rows.Scan(&id, &role, &body, &reply, &quote, &rawFiles); err != nil {
				rows.Close()
				return err
			}
			if role == "clara" {
				body = "Message from the account's Clara supervisor:\n" + body
			}
			if reply != "" && id == approvalMessageID(j.conversation, reply) {
				proposal, ok := ParseProposal(quote)
				if !ok {
					rows.Close()
					return ErrInvalid
				}
				body += "\n\nImplement the following approved plan:\n\n" + proposal.Markdown
			} else if quote != "" {
				chars := []rune(quote)
				body = "Replying to the following message:\n" + string(chars[:min(1000, len(chars))]) + "\n\n" + body
			}
			body, err = withAttachments(body, rawFiles)
			if err != nil {
				rows.Close()
				return err
			}
			message := model.NewUserMessage(body)
			message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: j.turn}
			input = append(input, message)
			ids = append(ids, id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(ids) == 0 {
			return err
		}
		next := *state
		next.Complete = false
		next.History = append(next.History, input...)
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, "UPDATE turn_inputs SET delivered=1 WHERE turn_id=? AND message_id=?", j.turn, id); err != nil {
				return err
			}
		}
		if err := writeCheckpoint(ctx, tx, j.turn, &next); err != nil {
			return err
		}
		*state = next
		return nil
	})
	return input, err
}

func (s *Service) stream(ctx context.Context, j job, state *checkpoint, language model.LanguageModel) error {
	clara := j.kind == "clara"
	var workspace atomic.Value
	workspace.Store(j.cwd)
	cwd := func() string { return workspace.Load().(string) }
	files := agentfs.Files{Store: s.Blobs, Devices: s.Devices, Account: j.account, CwdSource: cwd, RemoteAllowed: clara}
	for _, dir := range []string{"/.agents/skills", "/.agents/stickers"} {
		if err := s.Blobs.Mkdir(ctx, j.account, dir, 0755, true); err != nil {
			return err
		}
	}
	tools := tool.NewFiles(files, nil).All()
	tools = append(tools, agentfs.CommandTool(s.Blobs, s.Devices, j.account, cwd, clara), s.searchTool(j.account),
		s.sendFileTool(j, cwd), s.questionTool(j), s.workspaceTool(j, cwd, func(value string) { workspace.Store(value) }))
	instructions := "You are an Agent in Clara Cloud. Use local:/// for the account workspace. Report outcomes accurately."
	if clara {
		instructions = "You are " + j.title + ", the account's persistent Clara supervisor. Manage ordinary Agent conversations when useful. Use local:/// for the default workspace, ssh://DEVICE/path for commands and sftp://DEVICE/path for files on authorized devices."
	}
	instructions += "\n" + agentfs.LocalShellInstructions
	for _, name := range []string{"/AGENTS.md", "/.agents/MEMORY.md"} {
		if !clara && name == "/.agents/MEMORY.md" {
			continue
		}
		body, err := s.Blobs.Read(ctx, j.account, name)
		if err == nil {
			instructions += "\n\n" + string(body[:min(65536, len(body))])
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if catalog, err := s.Blobs.List(ctx, j.account, "/.agents/skills"); err == nil {
		paths := make(map[string]corefs.Path)
		for _, item := range catalog {
			if item.Mode.IsDir() {
				name := corefs.Path(item.Path).Base()
				paths[name] = corefs.Path(item.Path + "/SKILL.md")
			}
		}
		if len(paths) > 0 {
			tools = append(tools, tool.ReadSkill(files, paths))
			instructions += "\nList /.agents/skills to discover available skills. Use read_skill to load one."
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if s.Speech != nil && s.Speech.Enabled() {
		tools = append(tools, s.speechTool(j))
	}
	if clara {
		tools = append(tools, s.manageTool(j.account, j.turn))
	}
	plan := persistentPlan{s: s, j: j}
	tools = append(tools, tool.GetPlan(plan), tool.UpdatePlan(plan))
	tools = append(tools, s.goalTools(j)...)
	if j.plan {
		instructions += "\nThis is Plan Mode. Inspect and ask questions. Present a decision-complete plan and let the user enable execution separately."
		if !clara {
			instructions += "\nWhen the plan is ready for approval, enclose the complete Markdown plan in one standalone <proposed_plan> block. Put each opening and closing tag on its own line, outside code fences. Begin the plan with a descriptive heading. Do not emit this block while a decision is pending."
		}
		tools = tool.PlanTools(tools)
	}
	var steeringErr error
	drain := func() []model.Message {
		if steeringErr != nil {
			return nil
		}
		var input []model.Message
		input, steeringErr = s.receive(ctx, j, state)
		return input
	}
	if !j.plan {
		childFiles := tool.NewFiles(agentfs.Files{Store: s.Blobs, Devices: s.Devices, Account: j.account, Cwd: "local:///"}, nil)
		childTools := []tool.Tool{childFiles.Read(), childFiles.List(), childFiles.Stat(), childFiles.Grep(), childFiles.Glob(), s.searchTool(j.account)}
		names := make([]string, 0, len(childTools))
		for _, item := range childTools {
			names = append(names, item.Info().Name)
		}
		manager := tool.NewTaskManager(func(_ context.Context, spec tool.TaskSpec, _ *tool.TaskScope) (tool.TaskSetup, error) {
			if spec.Role != "researcher" || spec.Model != "" || spec.Reasoning != "" {
				return tool.TaskSetup{}, ErrInvalid
			}
			return tool.TaskSetup{Model: language, Tools: childTools, Instructions: "You are a read-only researcher delegated by a Clara Cloud Agent."}, nil
		}, 3, 1)
		scope := manager.Scope(ctx, j.turn, tool.ScopeOptions{AllowedTools: names, History: func() []model.Message { return append([]model.Message(nil), state.History...) },
			Publish: func(ctx context.Context, info tool.TaskInfo) error {
				return s.Emit(ctx, j.conversation, j.turn, "task", info.Name+" · "+info.Status)
			}})
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = scope.Close(cleanup)
		}()
		tools = append(tools, tool.SpawnAgent(scope), tool.RunTask(scope), tool.SendMessage(scope), tool.FollowupTask(scope), tool.WaitAgent(scope), tool.ListAgents(scope), tool.CloseAgent(scope), tool.InterruptAgent(scope))
		instructions += "\nWhen delegating to a child Agent, use the researcher role and wait for the result before finishing."
	}
	engine := core.NewAgent(language, core.WithSystemPrompt(instructions), core.WithTools(tools...), core.WithMaxSteps(40))
	var options model.ProviderOptions
	if j.effort != "" {
		options.ReasoningEffort = model.ReasoningEffortOption(model.ReasoningEffort(j.effort))
	}
	compact := modelCompactor(language)
	toolCalls := make(map[string]int64)
	progressSaved := false
	_, err := engine.Stream(ctx, core.AgentStreamCall{
		ProviderOptions: options,
		Messages:        state.History,
		Steer:           drain,
		FollowUp:        drain,
		PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			if s.QuotaTokensPerMonth > 0 {
				used, err := monthUsage(ctx, s.DB, j.account)
				if err != nil {
					return ctx, core.PrepareStepResult{}, err
				}
				if used >= s.QuotaTokensPerMonth {
					return ctx, core.PrepareStepResult{}, ErrTokenQuota
				}
			}
			history, err := compact.Fit(ctx, language, instructions, step.Messages, tools)
			return ctx, core.PrepareStepResult{History: history}, err
		},
		OnHistory: func(history []model.Message) error {
			state.History = history
			return s.save(ctx, j, state)
		},
		OnChunk: func(part model.StreamPart) error {
			if part.Type == model.StreamPartTypeFinish {
				state.StagedFinal = part.FinishReason == model.FinishReasonStop
			}
			if part.Type == model.StreamPartTypeTextDelta && part.Delta != "" {
				return s.Emit(ctx, j.conversation, j.turn, "text.delta", part.Delta)
			}
			return nil
		},
		OnModelMessages: func(messages []model.Message) error {
			state.Staged, state.Results, state.Effects = messages, make(map[string]model.Message), make(map[string]bool)
			clear(toolCalls)
			progressSaved = false
			if !clara && !state.StagedFinal {
				if text := toolProgress(messages); text != "" {
					progressSaved = true
					return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
						if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
							return err
						}
						return insertEvent(ctx, tx, j.conversation, j.turn, "progress", text)
					})
				}
			}
			return s.save(ctx, j, state)
		},
		OnToolCall: func(call model.ToolCallContent) error {
			if clara {
				return s.Emit(ctx, j.conversation, j.turn, "tool", call.ToolName)
			}
			if call.ToolName == "request_user_input" {
				return nil
			}
			sequence, err := s.recordToolCall(ctx, j, call)
			if err == nil {
				toolCalls[call.ToolCallID] = sequence
			}
			return err
		},
		AuthorizeTool: func(toolCtx context.Context, info model.ToolInfo, call model.ToolCall) error {
			if j.plan {
				return tool.PlanOnly(toolCtx, info, call)
			}
			if info.Effect == tool.EffectRead || info.Name == "request_user_input" {
				return nil
			}
			state.Effects[call.ID] = true
			return s.save(ctx, j, state)
		},
		OnToolResult: func(result model.ToolResultContent) error {
			if state.Results == nil {
				return nil
			}
			state.Results[result.ToolCallID] = model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
				model.ToolResultPart{ToolCallID: result.ToolCallID, Output: result.Result, ClientMetadata: result.ClientMetadata},
			}}
			if sequence := toolCalls[result.ToolCallID]; !clara && sequence != 0 {
				return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
					if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
						return err
					}
					return recordToolResult(ctx, tx, j, sequence, result)
				})
			}
			return s.save(ctx, j, state)
		},
		OnStepFinish: func(step core.StepResult) error {
			state.History = append(state.History, step.Messages...)
			state.Staged, state.Results, state.Effects, state.StagedFinal = nil, nil, nil, false
			var text strings.Builder
			for _, part := range step.Content {
				if value, ok := model.AsContentType[model.TextContent](part); ok {
					text.WriteString(value.Text)
				}
			}
			if text.Len() > 0 {
				state.Final = text.String()
			}
			state.Complete = step.FinishReason == model.FinishReasonStop
			if err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
				if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
					return err
				}
				if err := recordUsage(ctx, tx, j.account, step.Usage); err != nil {
					return err
				}
				return chargeGoal(ctx, tx, j.conversation, step.Usage)
			}); err != nil {
				return err
			}
			if !state.Complete && !progressSaved && text.Len() > 0 {
				if err := s.Emit(ctx, j.conversation, j.turn, "step.text", text.String()); err != nil {
					return err
				}
			}
			return s.Emit(ctx, j.conversation, j.turn, "step", "")
		},
	})
	return errors.Join(err, steeringErr)
}

func (s *Service) complete(ctx context.Context, j job, state *checkpoint) (bool, error) {
	var done bool
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		var pending int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM turn_inputs WHERE turn_id=? AND delivered=0", j.turn).Scan(&pending); err != nil || pending > 0 {
			return err
		}
		done = true
		return finishTurn(ctx, tx, j, state, "completed", "")
	})
	return done, err
}

func (s *Service) finish(ctx context.Context, j job, state *checkpoint, status, detail string) error {
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.DB.Transaction(write, func(tx *sql.Tx) error {
		return finishTurn(write, tx, j, state, status, detail)
	})
}

func finishTurn(ctx context.Context, tx *sql.Tx, j job, state *checkpoint, status, detail string) error {
	if err := writeCheckpoint(ctx, tx, j.turn, state); err != nil {
		return err
	}
	if state.Final != "" {
		isProposal := false
		if j.plan && j.kind == "ordinary" && status == "completed" {
			_, isProposal = ParseProposal(state.Final)
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at,plan_proposal) VALUES(?,?,?,?,?,?,?)",
			j.turn+":answer", j.conversation, j.turn, "assistant", state.Final, now(), isProposal)
		if err != nil {
			return err
		}
	}
	if status == "completed" {
		_, err := tx.ExecContext(ctx, `INSERT INTO channel_outbox(turn_id,binding_id,body,reply_key,files)
		SELECT ?, ci.binding_id, ?, ci.reply_key, (SELECT json_group_array(json(body)) FROM
		(SELECT body FROM messages WHERE turn_id=? AND role='attachment' ORDER BY sequence LIMIT 10))
		FROM channel_inputs ci
		WHERE ci.message_id = (SELECT id FROM messages WHERE turn_id=? AND role IN ('user','clara','channel','automation','goal') ORDER BY sequence DESC LIMIT 1)
		AND (?<>'' OR EXISTS(SELECT 1 FROM messages WHERE turn_id=? AND role='attachment'))`,
			j.turn, state.Final, j.turn, j.turn, state.Final, j.turn)
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE turns SET state=?,error=?,finished_at=? WHERE id=?", status, detail, now(), j.turn); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversations SET stream_floor=max(stream_floor,coalesce(
	(SELECT max(sequence) FROM events WHERE turn_id=? AND kind='text.delta'),0)) WHERE id=?`, j.turn, j.conversation); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM events WHERE turn_id=? AND kind='text.delta'", j.turn); err != nil {
		return err
	}
	return insertEvent(ctx, tx, j.conversation, j.turn, "state", status)
}

func modelCompactor(language model.LanguageModel) prompt.Compactor {
	compact := prompt.Compactor{BudgetBytes: 1 << 20}
	if limits, ok := language.(interface {
		ModelLimits() (int64, int64, []string)
	}); ok {
		window, output, _ := limits.ModelLimits()
		if window > 0 {
			compact.BudgetBytes = 0
			compact.BudgetTokens = window - output
			compact.TriggerTokens = max(1, window-window/10)
		}
		if projection, ok := language.(interface {
			Project([]model.Message) []model.Message
		}); ok {
			compact.Project = projection.Project
		}
	}
	return compact
}
