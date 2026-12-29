package agent

import (
	"context"
	"encoding/json"
	"sync/atomic"

	"clara/ent/cloud/conversation"
	agenttools "clara/internal/agent/tools"
	"clara/internal/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func resultJSON(value any) (tool.Result, error) {
	body, err := json.Marshal(value)
	return tool.TextResult(string(body)), err
}

func (s *Service) runWorkspaceFiles(j job, cwd func() string) agentfs.Files {
	return agentfs.Files{
		Store: s.Blobs, Devices: s.Devices, Account: j.account, LocalRoot: workspaceRoot(j.project), CwdSource: cwd,
		RemoteAllowed: j.remoteWorkspaceAllowed(), PlainMountPaths: j.kind == "ordinary",
		WorkspaceOptions: s.workspaceOptions(j),
	}
}

func (s *Service) workspaceTools(j job, initial string, persist bool) (agentfs.Files, []tool.Tool) {
	var workspace atomic.Value
	root := workspaceRoot(j.project)
	workspace.Store(agentfs.WorkspaceCwd(initial, root))
	cwd := func() string { return workspace.Load().(string) }
	files := s.runWorkspaceFiles(j, cwd)
	pwd := agenttools.Pwd(files, func(ctx context.Context, value string) error {
		if persist {
			if err := s.DB.Conversation.Update().Where(conversation.IDEQ(j.conversation), conversation.AccountIDEQ(j.account)).SetCwd(value).Exec(ctx); err != nil {
				return err
			}
		}
		workspace.Store(value)
		return nil
	})
	items := []tool.Tool{pwd}
	if files.RemoteAllowed {
		items = append(items, agenttools.Shell(files))
	}
	return files, items
}

func (s *Service) assembleTools(j job, checkpoints ...*checkpoint) ([]tool.Tool, func() string) {
	files, workspace := s.workspaceTools(j, j.cwd, j.tick == nil)
	cwd := files.CwdSource
	tools := files.Tools().All()
	tools = append(tools, tool.ReadOutput(), s.listStorageTrashTool(j), s.restoreStorageTrashTool(j))
	tools = append(tools, workspace...)
	tools = append(tools, s.searchTool(j.account, j.conversation), s.listModelsTool(j.account))
	if !j.temporary {
		tools = append(tools, s.conversationSearchTool(j.account, j.conversation))
	}
	if j.kind == "clara" {
		tools = append(tools, s.Clara.messagingTools(j, cwd)...)
		tools = append(tools, s.faceExpressionTool(j))
		if j.tick == nil {
			tools = append(tools, skipReplyTool())
		}
	} else {
		tools = append(tools, s.sendFileTool(j, cwd))
	}
	tools = j.appendRecognitionTools(tools, files)
	var plan tool.PlanStore = persistentPlan{s: s, j: j}
	if j.tick != nil {
		plan = &tool.MemoryPlan{}
	}
	updatePlan := tool.UpdatePlan(plan)
	if j.planID != "" {
		updatePlan = tool.UpdateTrackedPlan(func(ctx context.Context, update tool.PlanUpdate) error {
			if len(checkpoints) == 0 {
				return ErrInvalid
			}
			return s.updateTrackedPlan(ctx, j, checkpoints[0], update)
		})
	}
	tools = append(tools, tool.GetPlan(plan), updatePlan)
	if s.Calendar != nil {
		tools = append(tools, s.calendarReadTools(j.account)...)
		tools = append(tools, s.calendarWriteTools(j)...)
	}
	tools = append(tools, j.web...)
	return tools, cwd
}

func appendRunTools(j job, tools []tool.Tool, language model.LanguageModel, views *imageViewSession, editor *contextEditor, tasks *tool.TaskScope) []tool.Tool {
	if j.kind == "ordinary" {
		tools = append(tools, tool.QuestionTools()...)
	}
	if views.limits.supported {
		tools = append(tools, views.pdfReadTool(tasks))
	}
	tools = append(tools, editor.tools(language)...)
	closeAgent := tool.CloseAgent(tasks)
	if j.researchCleanup != nil {
		closeAgent = j.researchCleanup.closeAgent(tasks)
	}
	tools = append(tools, tool.SubagentTools(tasks, true)...)
	return append(tools, tool.SpawnAgent(tasks), tool.RunTask(tasks), tool.SendMessage(tasks), tool.FollowupTask(tasks),
		tool.WaitAgent(tasks), tool.ListAgents(tasks), closeAgent, tool.InterruptAgent(tasks))
}
