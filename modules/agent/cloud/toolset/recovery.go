package toolset

import (
	"context"

	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/codemode"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
)

func (s *Service) RecoverScriptTool(j turnstate.Job) func(context.Context, model.ToolCall) (any, error) {
	recoverSubagent := s.Subagents.RecoverSubagent(j)
	return func(ctx context.Context, call model.ToolCall) (any, error) {
		for _, group := range s.Extra {
			if group.RecoverScript != nil && group.Writes != nil && group.Writes(call.Name) {
				return group.RecoverScript(ctx, j, call)
			}
		}
		switch {
		case subagent.IsTool(call.Name):
			return recoverSubagent(ctx, call)
		default:
			return nil, codemode.ErrUncertain
		}
	}
}
