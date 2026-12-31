package checkpoint

import questiontool "clara/pkg/tool/question"

func (state *State) PauseForQuestions(batch *questiontool.Batch) {
	state.Questions = batch
	state.Complete, state.Final = true, ""
	state.PlanOutcome, state.PlanSummary = "", ""
	if state.Runtime != nil {
		state.Runtime.WakeAt = 0
	}
}
