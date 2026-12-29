package terminal

import (
	"strings"

	"clara/internal/setting"
)

func PromptTips(tui setting.TUI) []string {
	tips := []string{
		"Tip · /help lists commands and shortcuts",
		"Tip · /search finds saved chats",
		"Tip · /fork branches this chat",
		"Tip · /compact frees up context",
		"Tip · /model lets you set reasoning effort",
		"Tip · Type $ to browse enabled skills",
		"Tip · /run output shows command results",
	}
	keys := tui.Bindings("composer")
	addKey := func(action, description string) {
		if key := keys[action]; key != "" {
			tips = append(tips, "Tip · "+setting.KeyLabel(key)+" "+description)
		}
	}
	addKey("history_search", "searches input history")
	addKey("newline", "inserts a line break")
	addKey("cycle_mode", "switches Agent and Plan modes")
	addKey("delete_word", "deletes the previous word")
	return tips
}

func (a *app) clearSuggestion() {
	if a.suggestionResult != nil {
		a.conv.CancelSuggestion()
		a.suggestionResult = nil
	}
	a.suggestion = ""
}

func (a *app) canShowSuggestion() bool {
	return !a.busy() && a.op == nil && a.attachmentResults == nil && len(a.attachments)+len(a.editor.images) == 0 &&
		a.window == nil && a.picker == nil && a.question == nil && a.setup == nil
}

func (a *app) predicting() bool {
	return a.suggestionResult != nil && a.editor.text == "" && a.canShowSuggestion()
}

func (a *app) suggestionSuffix() string {
	if a.suggestion == "" || !a.canShowSuggestion() || a.editor.at != len(a.editor.text) {
		return ""
	}
	suffix, ok := strings.CutPrefix(a.suggestion, a.editor.text)
	if !ok {
		return ""
	}
	return suffix
}
