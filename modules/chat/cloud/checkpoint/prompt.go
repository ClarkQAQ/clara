package checkpoint

import chatlog "clara/internal/selected/chat/cloud/history"

func (state *State) DiscardLegacyPrompt() {
	if state.Rewrite != nil {
		for _, message := range state.History[:max(0, min(state.Rewrite.Prefix, len(state.History)))] {
			if chatlog.LegacyPromptMessage(message) {
				state.Rewrite.Prefix--
			}
		}
		state.Rewrite.History = chatlog.RemoveLegacyPrompt(state.Rewrite.History)
	}
	before := len(state.History)
	state.History = chatlog.RemoveLegacyPrompt(state.History)
	if len(state.History) != before {
		state.PromptWindow = nil
	}
}
