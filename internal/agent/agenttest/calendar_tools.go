package agenttest

import "clara/pkg/model"

func CalendarFixtureCall(name, input string) model.StreamResponse {
	return ResidentPartsStream(
		FixtureToolCall(name+"-fixture", name, input),
		model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	)
}
