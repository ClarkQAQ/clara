package execution

import (
	"encoding/json"

	msgcontract "clara/internal/selected/channels/agent/contract"
	ticktools "clara/internal/selected/personal-agent/agent"
	"clara/pkg/model"
	"clara/pkg/tool/session"
)

func TickToolMayNeedRecovery(call model.ToolCall) bool {
	switch call.Name {
	case "clara__plan__update", ticktools.ReportTickToolName, msgcontract.FaceExpressionToolName:
		return false
	case "clara__session__list", "clara__session__config", "clara__session__answer", "clara__project__list":
		return false
	case "clara__session__queue":
		var in session.Input
		return json.Unmarshal([]byte(call.Input), &in) == nil && in.QueueAction != ""
	case "clara__tick__manage_subscriptions":
		var input struct{ Action string }
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
			return false
		}
		switch input.Action {
		case "list":
			return false
		}
	}
	return true
}
