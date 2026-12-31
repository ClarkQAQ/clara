package demo

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/channels/agent"
	msgcontract "clara/internal/selected/channels/agent/contract"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/internal/selected/chat/cloud/subscriptions"
	"clara/internal/selected/chat/cloud/titles"
	"clara/internal/selected/models/cloud"
	ticktools "clara/internal/selected/personal-agent/agent"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
)

const demoPlanQuestion = "What should the health check return?"

type Fixture struct{}

func (Fixture) Provider() string { return "fixture" }

func (Fixture) Model() string { return "demo" }

func (Fixture) ReasoningLevels() []string { return relay.DemoModel().Efforts }

func DemoToolCall(id, name, input string) model.ToolCallContent {
	if core.ScriptNamespace(name) == "" {
		return model.ToolCallContent{ToolCallID: id, ToolName: name, Input: input}
	}
	return DemoScriptCall(id, fmt.Sprintf("return await tools[%q](%s)", name, input))
}

func DemoScriptCall(id, code string) model.ToolCallContent {
	input, _ := json.Marshal(map[string]string{"code": code})
	return model.ToolCallContent{ToolCallID: id, ToolName: "codemode", Input: string(input)}
}

func demoScript(id, code string) *model.Response {
	return &model.Response{Content: model.ResponseContent{DemoScriptCall(id, code)}, FinishReason: model.FinishReasonToolCalls}
}

func (Fixture) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if model.IsSuggestion(ctx) {
		for i := len(call.Prompt) - 2; i >= 0; i-- {
			input := call.Prompt[i]
			if !demoInput(input) {
				continue
			}
			for _, part := range input.Content {
				if text, ok := model.AsMessagePart[model.TextPart](part); ok && strings.Contains(text.Text, "NO_SUGGESTION") {
					return DemoText(""), nil
				}
			}
			break
		}
		return DemoText("补上回归测试"), nil
	}
	for _, item := range call.ScriptTools {
		if item.GetName() == "clara__verification__report" {
			return demoScript("demo-verification", `return await tools.clara__verification__report({status:"passed", evidence:"Demo delivery checked."})`), nil
		}
	}
	if DemoSummaryRequest(call) {
		return demoSummary(ctx, call.Prompt[:len(call.Prompt)-1])
	}
	if len(call.Tools) == 1 && call.Tools[0].GetName() == titles.ConversationTitleTool {
		return demoConversationTitle(ctx, call)
	}
	if demoOnlyNameChanges(call.Prompt) {
		return DemoText(""), nil
	}
	if response, ok := demoManagement(call); ok {
		return response, nil
	}
	var last, turn string
	var lastToolOutput string
	var ranTool, failedWrite bool
	var approved bool
	canReadInbox := slices.ContainsFunc(call.ScriptTools, func(t model.Tool) bool { return t.GetName() == msgcontract.InboxReadToolName })
	var inboxReads model.ResponseContent
	toolResults := make(map[string]bool)
	for _, message := range call.Prompt {
		if message.Role == model.MessageRoleDeveloper {
			for _, part := range message.Content {
				text, _ := model.AsMessagePart[model.TextPart](part)
				if start := strings.LastIndex(text.Text, "<collaboration_mode>"); start >= 0 {
					mode, _, _ := strings.Cut(text.Text[start:], "</collaboration_mode>")
					_, active, _ := strings.Cut(mode, "Active workflows: ")
					names := strings.Split(strings.TrimSuffix(strings.TrimSpace(active), "."), ", ")
					approved = slices.Contains(names, "approved_plan") || strings.Contains(mode, "<approved_plan_workflow>")
				}
			}
		}
		if message.Role == model.MessageRoleTool {
			ranTool = true
			for _, part := range message.Content {
				if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
					toolResults[result.ToolCallID] = true
					if _, failed := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Output); failed && (result.ToolCallID == "demo-html-write" || strings.HasPrefix(result.ToolCallID, "demo-file-write-")) {
						failedWrite = true
					}
					if output, ok := result.Output.(model.ToolResultOutputContentText); ok {
						lastToolOutput = output.Text
					}
				}
			}
		}
		if !demoInput(message) {
			continue
		}
		if ranTool || message.Metadata != nil && message.Metadata.TurnID != turn {
			last = ""
			inboxReads = nil
		}
		ranTool = false
		lastToolOutput = ""
		clear(toolResults)
		failedWrite = false
		if message.Metadata != nil {
			turn = message.Metadata.TurnID
		}
		for _, part := range message.Content {
			if text, ok := model.AsMessagePart[model.TextPart](part); ok {
				if id := DemoInboxMessageID(text.Text); canReadInbox && id != "" {
					input, _ := json.Marshal(messaging.InboxReadInput{MessageID: id})
					inboxReads = append(inboxReads, DemoToolCall("read_"+id, msgcontract.InboxReadToolName, string(input)))
					continue
				}
				last = text.Text
			}
		}
	}
	if len(inboxReads) > 0 {
		if !ranTool {
			return &model.Response{Content: inboxReads, FinishReason: model.FinishReasonToolCalls}, nil
		}
		if last == "" {
			return DemoText(""), nil
		}
	}
	body, channel, _ := splitDemoInput(last)
	if failedWrite {
		return DemoText("The demo file could not be written."), nil
	}
	if len(call.ScriptTools) == 0 {
		return DemoText("Demo reply: " + body), nil
	}
	if replies := questiontool.ParseReplies(body); len(replies) > 0 {
		if replies[0].Question == demoPlanQuestion {
			body = "PLAN_TEST"
			toolResults["demo-plan-list"] = true
		} else {
			return DemoText("Answers received."), nil
		}
	}
	for _, info := range call.ScriptTools {
		if info.GetName() == ticktools.ReportTickToolName {
			return demoHeartbeat(body, lastToolOutput, toolResults), nil
		}
	}
	for _, example := range examples {
		if response := example(DemoToolCall, DemoText, call.ScriptTools, body, channel, lastToolOutput, toolResults); response != nil {
			return response, nil
		}
	}
	if (body == "EXECUTION_STEPS_TEST" || body == "COMMAND_STREAM_TEST" || body == "CODEMODE_TEST") && !ranTool {
		return demoScript("demo-steps", `const dir = await tools.clara__library__list({path: "local:///mnt"})
return {dir, workspace: await tools.clara__source__list({})}`), nil
	}
	if body == "SWARM_THREAD_TEST" {
		var action model.ToolCallContent
		switch {
		case !toolResults["delegate"]:
			action = DemoToolCall("delegate", "clara__subagent__spawn", `{"name":"client","role":"general","task":"Create the demo client file."}`)
		case !toolResults["collect"]:
			action = DemoToolCall("collect", "clara__subagent__wait", `{"target":"client","timeout_ms":10000}`)
		case !toolResults["follow"]:
			action = DemoToolCall("follow", "clara__subagent__send", `{"follow":true,"to":"client","message":"TOOL_TEST SLOW_TEST Check that the client file is listed."}`)
		default:
			return DemoText("Demo delegation completed."), nil
		}
		return &model.Response{Content: model.ResponseContent{action}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "Create the demo client file." && !ranTool {
		return &model.Response{Content: model.ResponseContent{
			model.TextContent{Text: "Creating the client file."},
			model.ToolCallContent{ToolCallID: "create", ToolName: "write", Input: `{"path":"demo-client.txt","content":"client\nready\n"}`},
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "SWARM_TEAM_TEST" && !ranTool {
		suffix := "_" + turn[max(0, len(turn)-8):]
		launch := func(name, role, task string) model.ToolCallContent {
			return DemoToolCall(name, "clara__subagent__spawn", host.PromptJSON(map[string]string{"name": name + suffix, "role": role, "task": task}))
		}
		return &model.Response{Content: model.ResponseContent{
			launch("backend", "general", "SLOW_TEST Review the shared workspace."),
			DemoToolCall("backend-message", "clara__subagent__send", host.PromptJSON(map[string]string{"to": "backend" + suffix, "message": "TOOL_TEST List the workspace files."})),
			launch("frontend", "explorer", "Inspect the UI files."),
			launch("integration", "reviewer", "Verify the integration."),
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "FAIL_RUN_TEST" {
		return nil, errors.New("fixture run failure")
	}
	if approved {
		if toolResults["demo-plan-complete"] {
			return DemoText("Implemented the demo plan."), nil
		}
		return &model.Response{Content: model.ResponseContent{
			DemoToolCall("demo-plan-complete", "clara__plan__update", `{"plan":[{"step":"Implement and check the demo plan","status":"completed"}],"outcome":"completed","summary":"Verified the demo plan."}`),
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if strings.Contains(body, "QUESTION_UI_TEST") || strings.Contains(body, "QUEUE_HOLD_TEST") {
		return demoQuestions(body, toolResults), nil
	}
	if body == "TURN_FILES_TEST" || body == "TURN_FILES_TEST ONLY" {
		return demoTurnFiles(toolResults), nil
	}
	if strings.Contains(body, "PLAN_TEST") {
		if !toolResults["demo-plan-list"] {
			return &model.Response{Content: model.ResponseContent{
				model.TextContent{Text: "I will check the workspace first."},
				DemoToolCall("demo-plan-list", "clara__library__list", `{"path":"/"}`),
				DemoToolCall("demo-plan-stat", "clara__library__stat", `{"path":"/"}`),
			}, FinishReason: model.FinishReasonToolCalls}, nil
		}
		if strings.Contains(body, "ASK") && !toolResults["demo-plan-question"] {
			input := `{"questions":[{"id":"check","text":"` + demoPlanQuestion + `","options":["Basic status","Service details"]}]}`
			name := questiontool.Ask
			if strings.Contains(body, "ASYNC") {
				name = questiontool.AskAsync
			}
			return &model.Response{Content: model.ResponseContent{
				DemoToolCall("demo-plan-question", name, input),
			}, FinishReason: model.FinishReasonToolCalls}, nil
		}
		return DemoText("Follow these steps to implement it.\n\n<proposed_plan>\n# Add a health check\n\n## Goal\nReport the health of the service.\n\n## Implementation\nAdd a health check endpoint.\n\n## Verification\nCheck the response status and body.\n</proposed_plan>"), nil
	}
	if strings.Contains(body, "TIMELINE_LIVE_TEST") && ranTool {
		timer := time.NewTimer(2300 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if strings.Contains(body, "SLOW_TEST") {
		timer := time.NewTimer(800 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if (strings.Contains(body, "TOOL_TEST") || strings.Contains(body, "TIMELINE_LIVE_TEST")) && !ranTool {
		return &model.Response{Content: model.ResponseContent{
			model.TextContent{Text: "Checking workspace files"},
			DemoToolCall("demo-files", "clara__library__list", `{"path":"local:///mnt"}`),
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "CLARA_REACTION_TEST" && channel == "web" && !toolResults["demo-react"] {
		for _, info := range call.ScriptTools {
			if info.GetName() != "clara__message__react" {
				continue
			}
			header, _, ok := chatlog.ParseMessageHeader(last)
			if !ok {
				return nil, errors.New("fixture reaction is missing a message reference")
			}
			input, _ := json.Marshal(map[string]string{"message_id": header.ID, "emoji": "👍"})
			return &model.Response{Content: model.ResponseContent{DemoToolCall("demo-react", "clara__message__react", string(input))}, FinishReason: model.FinishReasonToolCalls}, nil
		}
	}
	for _, info := range call.ScriptTools {
		if body == "HTML_FILE_TEST" && (info.GetName() == chats.QuestionToolName || info.GetName() == "clara__message__send" && channel == "web") {
			return demoHTMLFile(turn, info.GetName(), toolResults), nil
		}
		if info.GetName() == chats.QuestionToolName {
			switch body {
			case "UI_TEST":
				return DemoText(demoUI), nil
			case "HTML_TEST":
				return DemoText(DemoHTML), nil
			case "HTML_CODE_TEST":
				return DemoText("这是一个点击计数器。\n\n```html\n<button onclick=\"this.textContent = Number(this.textContent) + 1\">0</button>\n```"), nil
			}
		}
		if info.GetName() == "clara__message__send" {
			if toolResults["demo-send"] {
				return DemoText(""), nil
			}
			if channel == "" || channel == "internal" {
				channel = "web"
			}
			input, _ := json.Marshal(chatlog.SendOutput{Channel: channel, Text: "Demo reply: " + body})
			return &model.Response{Content: model.ResponseContent{DemoToolCall("demo-send", "clara__message__send", string(input))}, FinishReason: model.FinishReasonToolCalls}, nil
		}
	}
	return DemoText("Demo reply: " + body), nil
}

const demoUI = "本周跑了 **32 公里**，周日的长跑占了四分之一。\n\n```clara-ui\n" + `{
  "type": "stack",
  "children": [
    {"type":"heading","text":"跑步周报"},
    {"type":"grid","columns":2,"children":[
      {"type":"metric","label":"累计里程","value":"32 km","change":"+14.3%"},
      {"type":"metric","label":"平均配速","value":"5′42″ / km"}
    ]},
    {"type":"chart","kind":"bar","title":"每日里程（公里）","labels":["周一","周二","周三","周四","周五","周六","周日"],"values":[3,5,0,6,4,6,8]},
    {"type":"progress","label":"周目标 40 公里","value":80},
    {"type":"button","label":"分析本周表现","prompt":"分析本周跑步表现，给出恢复建议。"}
  ]
}` + "\n```\n\n下周想怎么安排？\n\n```clara-ui\n" + `{
  "type":"form","title":"下周跑步计划","fields":[
    {"type":"select","label":"训练重点","options":["提高耐力","改善配速","轻松恢复"],"required":true},
    {"type":"range","label":"目标里程（公里）","min":10,"max":60,"step":5},
    {"type":"multiselect","label":"休息日","options":["周一","周二","周三","周四","周五","周六","周日"]}
  ],"submit":"填写计划草稿","prompt":"请根据下面的偏好安排下周的跑步计划。"
}` + "\n```"

//go:embed demo-tide.html
var DemoTide string

var DemoHTML = "拖动滑块可以改变波浪的高度。\n\n```clara-html 潮汐实验室\n" + DemoTide + "```"

func demoHTMLFile(turn, sendTool string, results map[string]bool) *model.Response {
	const writeID, sendID = "demo-html-write", "demo-html-send"
	path := "local:///mnt/demo-tide-" + turn[max(0, len(turn)-8):] + ".html"
	invoke := func(id, name string, input any) *model.Response {
		raw, _ := json.Marshal(input)
		call := DemoToolCall(id, name, string(raw))
		return &model.Response{Content: model.ResponseContent{call}, FinishReason: model.FinishReasonToolCalls}
	}
	if !results[writeID] {
		return invoke(writeID, "write", map[string]string{"path": path, "content": DemoTide})
	}
	if sendTool == "clara__message__send" {
		if results[sendID] {
			return DemoText("")
		}
		return invoke(sendID, sendTool, chatlog.SendOutput{Channel: "web", Attachments: []chatlog.SendAttachment{{Path: path, Type: "file"}}})
	}
	return DemoText("打开 [潮汐实验室](" + path + ")")
}

func StreamDemoText(ctx context.Context, text string, yield func(model.StreamPart) bool) bool {
	emit := func(value string) bool {
		return yield(model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: value})
	}
	if text != DemoHTML {
		return emit(text)
	}
	runes := []rune(text)
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	const chunks = 41
	for i := range chunks {
		if i > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-ticker.C:
			}
		}
		if !emit(string(runes[i*len(runes)/chunks : (i+1)*len(runes)/chunks])) {
			return false
		}
	}
	return true
}

func demoHeartbeat(instruction, lastOutput string, results map[string]bool) *model.Response {
	const search = "demo-tick-feedback"
	const report = "demo-tick-report"
	const send = "demo-tick-send"
	follow := demoHeartbeatFollow(instruction)
	var call model.ToolCallContent
	switch {
	case results[report]:
		return DemoText("")
	case follow != "":
		if !results[send] {
			call = DemoToolCall(send, "clara__message__send", `{"channel":"web","text":"Heartbeat fixture message."}`)
			break
		}
		input, _ := json.Marshal(map[string]any{"summary": "Reviewed the heartbeat fixture.",
			"checked_follow_ids": []string{follow}})
		call = DemoToolCall(report, ticktools.ReportTickToolName, string(input))
	case !results[search]:
		call = DemoToolCall(search, "clara__context__list", `{"scope":"all","feedback":"rated","limit":5}`)
	default:
		var page chatsearch.SearchPage
		if json.Unmarshal([]byte(lastOutput), &page) != nil || len(page.Messages) == 0 {
			return DemoText("")
		}
		call = DemoToolCall(report, ticktools.ReportTickToolName, `{"summary":"Reviewed recent conversations and reply feedback."}`)
	}
	return &model.Response{Content: model.ResponseContent{call}, FinishReason: model.FinishReasonToolCalls}
}

func demoHeartbeatFollow(instruction string) string {
	_, pending, ok := strings.Cut(instruction, "\nPending follow changes (JSON):\n")
	if !ok {
		return ""
	}
	line, _, _ := strings.Cut(pending, "\n")
	var follows []subscriptions.TickSubscription
	if json.Unmarshal([]byte(line), &follows) != nil {
		return ""
	}
	for _, follow := range follows {
		if follow.Target == "HEARTBEAT_SEND_TEST" {
			return follow.ID
		}
	}
	return ""
}

func demoTurnFiles(results map[string]bool) *model.Response {
	for _, name := range []string{"first", "second"} {
		id := "demo-file-write-" + name
		if !results[id] {
			call := DemoToolCall(id, "write", `{"path":"local:///outputs/turn-`+name+`.txt","content":"`+name+`"}`)
			return &model.Response{Content: model.ResponseContent{call}, FinishReason: model.FinishReasonToolCalls}
		}
	}
	return DemoText("[first](local:///outputs/turn-first.txt) [second](/outputs/turn-second.txt)")
}

func demoQuestions(body string, results map[string]bool) *model.Response {
	const color = `{"id":"color","text":"Which color would you like?","options":["Blue","Green","Orange"],"option_descriptions":["Keep the default color scheme","Use the green color scheme","Use the orange color scheme"],"recommended":"Blue"}`
	const preference = `{"id":"preference","text":"Describe your preference."}`
	name := questiontool.AskAsync
	if strings.Contains(body, "SYNC") && !strings.Contains(body, "ASYNC") {
		name = questiontool.Ask
	}
	ask := func(id, input string) *model.Response {
		return &model.Response{
			Content:      model.ResponseContent{DemoToolCall(id, name, input)},
			FinishReason: model.FinishReasonToolCalls,
		}
	}
	switch {
	case strings.Contains(body, "QUESTION_UI_TEST MULTI") && !results["demo-one"]:
		return &model.Response{Content: model.ResponseContent{
			DemoToolCall("demo-one", questiontool.Ask, `{"questions":[`+color+`,`+preference+`]}`),
			DemoToolCall("demo-two", questiontool.Ask, `{"questions":[{"id":"color","text":"Which editor do you use?","options":["VS Code","Neovim"]}]}`),
		}, FinishReason: model.FinishReasonToolCalls}
	case strings.Contains(body, "QUEUE_HOLD_TEST") && !results["demo-queue-hold"]:
		return ask("demo-queue-hold", `{"questions":[`+color+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST SYNC") && !results["demo-question-group"]:
		return ask("demo-question-group", `{"questions":[`+color+`,`+preference+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST GROUP") && !results["demo-question-group"]:
		return ask("demo-question-group", `{"questions":[`+color+`,`+preference+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST ASYNC") && !results["demo-question-color"]:
		return ask("demo-question-color", `{"questions":[`+color+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST ASYNC") && !results["demo-question-preference"]:
		return ask("demo-question-preference", `{"questions":[`+preference+`]}`)
	default:
		return DemoText("The demo questions are complete.")
	}
}

func demoConversationTitle(ctx context.Context, call model.Call) (*model.Response, error) {
	if len(call.Prompt) != 2 || len(call.Prompt[1].Content) != 1 {
		return nil, host.ErrInvalid
	}
	text, ok := model.AsMessagePart[model.TextPart](call.Prompt[1].Content[0])
	var input titles.ConversationTitleInput
	if !ok || json.Unmarshal([]byte(text.Text), &input) != nil {
		return nil, host.ErrInvalid
	}
	if strings.Contains(input.UserMessage, "TITLE_SHIMMER_TEST") {
		timer := time.NewTimer(2500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		if strings.Contains(input.UserMessage, "FAIL_TITLE_SHIMMER_TEST") {
			return nil, errors.New("fixture title generation failure")
		}
	}
	line, _, _ := strings.Cut(strings.TrimSpace(input.UserMessage), "\n")
	title := []rune("Demo · " + strings.TrimSpace(line))
	result, err := json.Marshal(titles.ConversationTitleResult{Title: string(title[:min(len(title), titles.ConversationTitleLimit)])})
	if err != nil {
		return nil, err
	}
	return &model.Response{
		Content: model.ResponseContent{model.ToolCallContent{
			ToolCallID: "demo-title", ToolName: titles.ConversationTitleTool, Input: string(result),
		}},
		FinishReason: model.FinishReasonToolCalls,
	}, nil
}

func DemoSummaryRequest(call model.Call) bool {
	if len(call.Prompt) < 2 || len(call.Tools) != 0 {
		return false
	}
	last := call.Prompt[len(call.Prompt)-1]
	if last.Role != model.MessageRoleUser || len(last.Content) != 1 {
		return false
	}
	instructions, ok := model.AsMessagePart[model.TextPart](last.Content[0])
	return ok && strings.HasPrefix(instructions.Text, prompt.Default("compact"))
}

func demoSummary(ctx context.Context, history []model.Message) (*model.Response, error) {
	var slow, fail bool
	for _, message := range history {
		for _, part := range message.Content {
			if text, ok := model.AsMessagePart[model.TextPart](part); ok {
				slow = slow || strings.Contains(text.Text, "SLOW_COMPACTION_TEST")
				fail = fail || strings.Contains(text.Text, "FAIL_COMPACTION_TEST")
			}
		}
	}
	if slow {
		timer := time.NewTimer(4500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		if fail {
			return nil, errors.New("fixture compaction failure")
		}
	}
	return DemoText("Compacted the demo conversation context."), nil
}

func DemoInboxMessageID(text string) string {
	header, _, ok := chatlog.ParseMessageHeader(text)
	if !ok || header.Channel != "internal" || header.Event != automations.AutomationInbox {
		return ""
	}
	return header.InboxMessageID
}

func splitDemoInput(text string) (body, channel, event string) {
	header, body, ok := chatlog.ParseMessageHeader(text)
	if !ok {
		return text, "", ""
	}
	for _, prompt := range []string{chatlog.ConversationLookupPrompt, chatlog.DeviceLookupPrompt} {
		if prefix, rest, found := strings.Cut(body, prompt); found {
			references, _, _ := strings.Cut(rest, "\n")
			if json.Valid([]byte(references)) {
				body = prefix + rest[len(references):]
			}
		}
	}
	return body, header.Channel, header.Event
}

func demoInput(message model.Message) bool {
	return message.Role == model.MessageRoleUser && (message.Metadata == nil || message.Metadata.Kind != "context") &&
		!demoNameChange(message)
}

func demoNameChange(message model.Message) bool {
	if message.Role != model.MessageRoleUser || message.Metadata == nil || message.Metadata.TurnID == "" {
		return false
	}
	for _, part := range message.Content {
		if text, ok := model.AsMessagePart[model.TextPart](part); ok {
			_, channel, event := splitDemoInput(text.Text)
			return channel == "internal" && event == chats.PersonalAgentNameChangedEvent
		}
	}
	return false
}

func demoOnlyNameChanges(messages []model.Message) bool {
	var latestNameChangeTurn string
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if demoNameChange(message) {
			if latestNameChangeTurn == "" {
				latestNameChangeTurn = message.Metadata.TurnID
			}
			continue
		}
		if demoInput(message) {
			return latestNameChangeTurn != "" && (message.Metadata == nil || message.Metadata.TurnID != latestNameChangeTurn)
		}
	}
	return latestNameChangeTurn != ""
}

func DemoText(text string) *model.Response {
	return &model.Response{Content: model.ResponseContent{model.TextContent{Text: text}}, FinishReason: model.FinishReasonStop}
}

func (d Fixture) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	response, err := d.Generate(ctx, call)
	if err != nil {
		return nil, err
	}
	return func(yield func(model.StreamPart) bool) {
		for _, part := range response.Content {
			switch item := part.(type) {
			case model.TextContent:
				if !yield(model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "text"}) ||
					!StreamDemoText(ctx, item.Text, yield) ||
					!yield(model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "text"}) {
					return
				}
			case model.ToolCallContent:
				part := model.StreamPart{Type: model.StreamPartTypeToolCall, ID: item.ToolCallID, ToolCallName: item.ToolName, ToolCallInput: item.Input}
				if !yield(part) {
					return
				}
			}
		}
		yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: response.FinishReason})
	}, nil
}

func (Fixture) GenerateObject(context.Context, model.ObjectCall) (*model.ObjectResponse, error) {
	return nil, errors.New("object generation is unavailable in demo mode")
}

func (Fixture) StreamObject(context.Context, model.ObjectCall) (model.ObjectStreamResponse, error) {
	return nil, errors.New("object generation is unavailable in demo mode")
}

type demoExample func(func(string, string, string) model.ToolCallContent, func(string) *model.Response, []model.Tool, string, string, string, map[string]bool) *model.Response
