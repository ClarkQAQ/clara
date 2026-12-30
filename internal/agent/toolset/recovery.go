package toolset

import (
	"context"

	"clara/internal/agent/tools/reminder"
	turnstate "clara/internal/agent/turn"
	"clara/pkg/codemode"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
)

func (s *Service) RecoverScriptTool(j turnstate.Job) func(context.Context, model.ToolCall) (any, error) {
	recoverSubagent := s.Subagents.RecoverSubagent(j)
	return func(ctx context.Context, call model.ToolCall) (any, error) {
		switch {
		case reminder.Writes(call.Name):
			return s.Reminders.RecoverScript(ctx, j, call)
		case subagent.IsTool(call.Name):
			return recoverSubagent(ctx, call)
		default:
			return nil, codemode.ErrUncertain
		}
	}
}
