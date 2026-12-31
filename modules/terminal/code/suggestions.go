package terminal

import (
	"strings"

	"clara/internal/selected/settings/code"
)

func PromptTips(tui setting.TUI) []string {
	tips := []string{
		"/help lists commands and shortcuts",
		"/new starts a fresh chat",
		"/resume reopens a saved chat",
		"/search finds text in saved chats",
		"/fork branches this chat",
		"/model sets reasoning effort",
		"/context shows token estimates",
		"/compact summarizes older turns",
		"/fold keeps the latest exchange",
		"/plan propose turns a reply into a plan",
		"/plan checklist shows progress",
		"/plan continue resumes a plan",
		"/queue opens pending messages",
		"/queue follow TEXT queues a reply",
		"/run answer reopens questions",
		"/run output lets you copy results",
		"/pwd shows the working directory",
		"/terminal lists shell windows",
		"/terminal open starts a shell",
		"/cloud login connects Clara Cloud",
		"/mcp shows server connections",
		"/skills lets you toggle skills",
		"Type $ to browse enabled skills",
		"/attach PATH adds a local image",
	}
	keys := tui.Bindings("composer")
	addKey := func(action, description string) {
		if key := keys[action]; key != "" {
			tips = append(tips, setting.KeyLabel(key)+" "+description)
		}
	}
	addKey("history_search", "searches input history")
	addKey("history_previous", "recalls earlier input")
	addKey("complete_command", "completes slash commands")
	addKey("newline", "inserts a line break")
	addKey("cycle_mode", "switches Agent and Plan")
	addKey("paste_image", "pastes an image")
	addKey("attachments", "shows attached images")
	addKey("word_left", "moves back one word")
	addKey("delete_word", "deletes the previous word")
	addKey("kill_to_start", "deletes to the line start")
	addKey("kill_to_end", "deletes to the line end")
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
		a.window == nil && a.picker == nil && a.question == nil && a.setup == nil && a.loginForm == nil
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
