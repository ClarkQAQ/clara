package toolset

import (
	"context"

	"clara/internal/agent/checkpoint"
	"clara/internal/agent/host"
	"clara/internal/agent/tools/billing"
	contexttools "clara/internal/agent/tools/context"
	"clara/internal/agent/tools/messaging"
	plantools "clara/internal/agent/tools/plan"
	"clara/internal/agent/tools/settings"
	"clara/internal/agent/tools/transfer"
	turnstate "clara/internal/agent/turn"
	wallet "clara/internal/billing"
	"clara/pkg/model"
	"clara/pkg/tool"
	plantool "clara/pkg/tool/plan"
	questiontool "clara/pkg/tool/question"
	"clara/pkg/tool/subagent"
)

func (s *Service) Assemble(j turnstate.Job, checkpoints ...*checkpoint.State) ([]tool.Tool, func() string) {
	files, workspace := s.Workspace.WorkspaceTools(j, j.Cwd)
	cwd := files.CwdSource
	tools := files.Tools().All()
	tools = append(tools, settings.Tools(j.Account, s.Preferences)...)
	service := wallet.Service{DB: s.DB}
	if s.ToolChannels != nil && s.ToolChannels.Wallet.DB != nil {
		service = s.ToolChannels.Wallet
	}
	tools = append(tools, billing.Tools(j.Account, service, s.Usage.Read)...)
	tools = append(tools, s.Library.Tools(j, files)...)
	if files.RemoteAllowed {
		tools = append(tools, transfer.Tools(files)...)
	}
	tools = append(tools, workspace...)
	tools = append(tools, s.ContextTools.List(j.Account, j.Conversation), s.ContextTools.Read(j.Account, j.Conversation), s.ModelTools.List(j.Account))
	if !j.Temporary {
		tools = append(tools, s.Management(j)...)
		if s.AutomationSecrets != nil {
			tools = append(tools, s.AutomationTools.Tools(j)...)
		}
	}
	if j.Kind == "clara" {
		tools = append(tools, s.Messages.MessagingTools(j, cwd)...)
		tools = append(tools, s.Messages.FaceExpressionTool(j))
		if j.Tick == nil {
			tools = append(tools, messaging.SkipReplyTool())
		}
	}
	tools = j.AppendRecognitionTools(tools, files)
	var plan plantool.Store = plantools.Store{Events: s.Events, Job: j}
	if j.Tick != nil {
		plan = &plantool.Memory{}
	}
	updatePlan := plantool.UpdateTool(plan)
	if j.PlanID != "" {
		updatePlan = plantool.UpdateTracked(func(ctx context.Context, update plantool.Update) error {
			if len(checkpoints) == 0 {
				return host.ErrInvalid
			}
			return s.Conversations.UpdateTrackedPlan(ctx, j, checkpoints[0], update)
		})
	}
	tools = append(tools, plantool.Get(plan), updatePlan)
	tools = append(tools, s.Reminders.Read(j.Account)...)
	tools = append(tools, s.Reminders.Write(j)...)
	tools = append(tools, j.Web...)
	return tools, cwd
}

func AppendRun(j turnstate.Job, tools []tool.Tool, language model.LanguageModel, editor *contexttools.Editor, tasks *subagent.Scope) []tool.Tool {
	if j.Kind == "ordinary" {
		tools = append(tools, questiontool.Tools()...)
	}
	tools = append(tools, editor.Tools(language)...)
	for _, item := range subagent.Tools(tasks, true) {
		if item.Info().Name == "clara__subagent__close" && j.ResearchCleanup != nil {
			item = j.ResearchCleanup.CloseAgent(tasks)
		}
		tools = append(tools, item)
	}
	return tools
}

func (s *Service) Management(j turnstate.Job) []tool.Tool {
	return append(s.SessionTools.Tools(j), s.ProjectTools.Tools(j)...)
}
