package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"clara/internal/relay"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const demoPlanQuestion = "What should the health check return?"

type Demo struct{}

func (Demo) Provider() string          { return "fixture" }
func (Demo) Model() string             { return "demo" }
func (Demo) ReasoningLevels() []string { return relay.DemoModel().Efforts }

func demoToolCall(id, name, input string) model.ToolCallContent {
	if name == "manage_conversations" {
		var params map[string]any
		if json.Unmarshal([]byte(input), &params) == nil {
			for _, op := range managementActions {
				if params["action"] == op.action {
					name = op.name
					delete(params, "action")
					body, _ := json.Marshal(params)
					input = string(body)
					break
				}
			}
		}
	}
	if core.ScriptNamespace(name) == "" {
		return model.ToolCallContent{ToolCallID: id, ToolName: name, Input: input}
	}
	return demoScriptCall(id, fmt.Sprintf("return await tools[%q](%s)", name, input))
}

func demoScriptCall(id, code string) model.ToolCallContent {
	input, _ := json.Marshal(map[string]string{"code": code})
	return model.ToolCallContent{ToolCallID: id, ToolName: "codemode", Input: string(input)}
}

func demoScript(id, code string) *model.Response {
	return &model.Response{Content: model.ResponseContent{demoScriptCall(id, code)}, FinishReason: model.FinishReasonToolCalls}
}

func (Demo) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	for _, item := range call.ScriptTools {
		if item.GetName() == "report_verification" {
			return demoScript("demo-verification", `return await tools.report_verification({status:"passed", evidence:"Demo delivery checked."})`), nil
		}
	}
	if demoSummaryRequest(call) {
		return demoSummary(ctx, call.Prompt[:len(call.Prompt)-1])
	}
	if len(call.Tools) == 1 && call.Tools[0].GetName() == conversationTitleTool {
		return demoConversationTitle(ctx, call)
	}
	if demoOnlyNameChanges(call.Prompt) {
		return demoText(""), nil
	}
	if response, ok := demoManagement(call); ok {
		return response, nil
	}
	var last, turn string
	var lastToolOutput string
	var ranTool bool
	var approved bool
	canReadInbox := slices.ContainsFunc(call.ScriptTools, func(t model.Tool) bool { return t.GetName() == inboxReadToolName })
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
		if message.Metadata != nil {
			turn = message.Metadata.TurnID
		}
		for _, part := range message.Content {
			if text, ok := model.AsMessagePart[model.TextPart](part); ok {
				if id := demoInboxMessageID(text.Text); canReadInbox && id != "" {
					input, _ := json.Marshal(inboxReadInput{MessageID: id})
					inboxReads = append(inboxReads, demoToolCall("read_"+id, inboxReadToolName, string(input)))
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
			return demoText(""), nil
		}
	}
	body, channel, _ := splitDemoInput(last)
	if len(call.ScriptTools) == 0 {
		return demoText("Demo reply: " + body), nil
	}
	if replies := tool.ParseQuestionReplies(body); len(replies) > 0 {
		if replies[0].Question == demoPlanQuestion {
			body = "PLAN_TEST"
			toolResults["demo-plan-list"] = true
		} else {
			return demoText("Answers received."), nil
		}
	}
	for _, info := range call.ScriptTools {
		if info.GetName() == reportTickToolName {
			return demoHeartbeat(body, lastToolOutput, toolResults), nil
		}
	}
	if response := demoCalendar(call.ScriptTools, body, channel, lastToolOutput, toolResults); response != nil {
		return response, nil
	}
	if (body == "EXECUTION_STEPS_TEST" || body == "COMMAND_STREAM_TEST") && !ranTool {
		command := "for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14; do echo tick $i; sleep 1; done"
		input, _ := json.Marshal(map[string]string{"command": command})
		call := model.ToolCallContent{ToolCallID: "demo-stream", ToolName: "bash", Input: string(input)}
		if body == "EXECUTION_STEPS_TEST" {
			call = demoScriptCall("demo-steps", `const dir = await tools.list({path: "/"})
const run = await tools.bash(`+string(input)+`)
return {exitCode: run.exitCode}`)
		}
		return &model.Response{Content: model.ResponseContent{
			model.TextContent{Text: "Checking the account sandbox"}, call,
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "CODEMODE_TEST" && !ranTool {
		return demoScript("demo-terminal", `const frame = await tools.clara.terminal.open({command:"echo Clara"})
return frame.output`), nil
	}
	if body == "SWARM_THREAD_TEST" {
		var action model.ToolCallContent
		switch {
		case !toolResults["delegate"]:
			action = demoToolCall("delegate", "spawn_agent", `{"task_name":"client","display_name":"Client","role":"general","message":"Create the demo client file."}`)
		case !toolResults["collect"]:
			action = demoToolCall("collect", "wait_agent", `{"target":"client","timeout_ms":10000}`)
		case !toolResults["follow"]:
			action = demoToolCall("follow", "followup_task", `{"target":"client","message":"TOOL_TEST SLOW_TEST Check the client output."}`)
		default:
			return demoText("Demo delegation completed."), nil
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
		return &model.Response{Content: model.ResponseContent{
			demoToolCall("backend", "spawn_agent", `{"task_name":"backend","display_name":"Backend","role":"general","message":"SLOW_TEST Review the shared workspace."}`),
			demoToolCall("backend-message", "send_message", `{"target":"backend","message":"TOOL_TEST Check the command output."}`),
			demoToolCall("frontend", "spawn_agent", `{"task_name":"frontend","display_name":"Frontend","role":"explorer","message":"Inspect the UI files."}`),
			demoToolCall("integration", "spawn_agent", `{"task_name":"integration","display_name":"Integration","role":"reviewer","message":"Verify the integration."}`),
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "FAIL_RUN_TEST" {
		return nil, errors.New("fixture run failure")
	}
	if approved {
		if toolResults["demo-plan-complete"] {
			return demoText("Implemented the demo plan."), nil
		}
		return &model.Response{Content: model.ResponseContent{
			demoToolCall("demo-plan-complete", "update_plan", `{"plan":[{"step":"Implement and check the demo plan","status":"completed"}],"status":"completed","summary":"Verified the demo plan."}`),
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if strings.Contains(body, "QUESTION_UI_TEST") || strings.Contains(body, "QUEUE_HOLD_TEST") {
		return demoQuestions(body, toolResults), nil
	}
	if body == "TURN_FILES_TEST" || body == "TURN_FILES_TEST ONLY" {
		return demoTurnFiles(toolResults, lastToolOutput, body == "TURN_FILES_TEST ONLY"), nil
	}
	if strings.Contains(body, "PLAN_TEST") {
		if !toolResults["demo-plan-list"] {
			return &model.Response{Content: model.ResponseContent{
				model.TextContent{Text: "I will check the workspace first."},
				demoToolCall("demo-plan-list", "list", `{"path":"/"}`),
				demoToolCall("demo-plan-stat", "stat", `{"path":"/"}`),
			}, FinishReason: model.FinishReasonToolCalls}, nil
		}
		if strings.Contains(body, "ASK") && !toolResults["demo-plan-question"] {
			input := `{"questions":[{"id":"check","text":"` + demoPlanQuestion + `","options":["Basic status","Service details"]}]}`
			name := tool.QuestionTool
			if strings.Contains(body, "ASYNC") {
				name = tool.AsyncQuestionTool
			}
			return &model.Response{Content: model.ResponseContent{
				demoToolCall("demo-plan-question", name, input),
			}, FinishReason: model.FinishReasonToolCalls}, nil
		}
		return demoText("Follow these steps to implement it.\n\n<proposed_plan>\n# Add a health check\n\n## Goal\nReport the health of the service.\n\n## Implementation\nAdd a health check endpoint.\n\n## Verification\nCheck the response status and body.\n</proposed_plan>"), nil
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
		command := "printf sandbox"
		if strings.Contains(body, "TIMELINE_LIVE_TEST") {
			command += `; printf '\n%s\n' '` + strings.Repeat("x", 800) + `'; printf '` + strings.Repeat(`sandbox log line\n`, 24) + `'`
		}
		input, _ := json.Marshal(map[string]string{"command": command})
		return &model.Response{Content: model.ResponseContent{
			model.TextContent{Text: "Checking the account sandbox"},
			model.ToolCallContent{ToolCallID: "demo-shell", ToolName: "bash", Input: string(input)},
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "CLARA_REACTION_TEST" && channel == "web" && !toolResults["demo-react"] {
		for _, info := range call.ScriptTools {
			if info.GetName() != "message_react" {
				continue
			}
			header, _, ok := parseMessageHeader(last)
			if !ok {
				return nil, errors.New("fixture reaction is missing a message reference")
			}
			input, _ := json.Marshal(map[string]string{"message_id": header.id, "emoji": "👍"})
			return &model.Response{Content: model.ResponseContent{demoToolCall("demo-react", "message_react", string(input))}, FinishReason: model.FinishReasonToolCalls}, nil
		}
	}
	for _, info := range call.ScriptTools {
		if body == "HTML_FILE_TEST" && (info.GetName() == "file_send" || info.GetName() == "message_send" && channel == "web") {
			return demoHTMLFile(turn, info.GetName(), toolResults, lastToolOutput), nil
		}
		if info.GetName() == questionToolName {
			switch body {
			case "UI_TEST":
				return demoText(demoUI), nil
			case "HTML_TEST":
				return demoText(demoHTML), nil
			case "HTML_CODE_TEST":
				return demoText("这是一个点击计数器。\n\n```html\n<button onclick=\"this.textContent = Number(this.textContent) + 1\">0</button>\n```"), nil
			}
		}
		if info.GetName() == "message_send" {
			if toolResults["demo-send"] {
				return demoText(""), nil
			}
			if channel == "" || channel == "internal" {
				channel = "web"
			}
			input, _ := json.Marshal(SendOutput{Channel: channel, Text: "Demo reply: " + body})
			return &model.Response{Content: model.ResponseContent{demoToolCall("demo-send", "message_send", string(input))}, FinishReason: model.FinishReasonToolCalls}, nil
		}
	}
	return demoText("Demo reply: " + body), nil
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
var demoTide string

var demoHTML = "拖动滑块可以改变波浪的高度。\n\n```clara-html 潮汐实验室\n" + demoTide + "```"

func demoHTMLFile(turn, sendTool string, results map[string]bool, output string) *model.Response {
	const writeID, sendID = "demo-html-write", "demo-html-send"
	path := "local:///mnt/demo-tide-" + turn[max(0, len(turn)-8):] + ".html"
	invoke := func(id, name string, input any) *model.Response {
		raw, _ := json.Marshal(input)
		call := demoToolCall(id, name, string(raw))
		return &model.Response{Content: model.ResponseContent{call}, FinishReason: model.FinishReasonToolCalls}
	}
	if !results[writeID] {
		return invoke(writeID, "write", map[string]string{"path": path, "content": demoTide})
	}
	if sendTool == "message_send" {
		if results[sendID] {
			return demoText("")
		}
		return invoke(sendID, sendTool, SendOutput{Channel: "web", Attachments: []SendAttachment{{Path: path, Type: "file"}}})
	}
	if !results[sendID] {
		return invoke(sendID, sendTool, map[string]string{"path": path})
	}
	if link, ok := strings.CutPrefix(output, "File attached: "); ok {
		return demoText("打开潮汐实验室 " + link)
	}
	return demoText("The HTML file could not be attached.")
}

func streamDemoText(ctx context.Context, text string, yield func(model.StreamPart) bool) bool {
	emit := func(value string) bool {
		return yield(model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: value})
	}
	if text != demoHTML {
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
		return demoText("")
	case follow != "":
		if !results[send] {
			call = demoToolCall(send, "message_send", `{"channel":"web","text":"Heartbeat fixture message."}`)
			break
		}
		input, _ := json.Marshal(map[string]any{"summary": "Reviewed the heartbeat fixture.",
			"checked_follow_ids": []string{follow}})
		call = demoToolCall(report, reportTickToolName, string(input))
	case !results[search]:
		call = demoToolCall(search, "message_search", `{"scope":"all","feedback":"rated","limit":5}`)
	default:
		var page SearchPage
		if json.Unmarshal([]byte(lastOutput), &page) != nil || len(page.Messages) == 0 {
			return demoText("")
		}
		call = demoToolCall(report, reportTickToolName, `{"summary":"Reviewed recent conversations and reply feedback."}`)
	}
	return &model.Response{Content: model.ResponseContent{call}, FinishReason: model.FinishReasonToolCalls}
}

func demoHeartbeatFollow(instruction string) string {
	_, pending, ok := strings.Cut(instruction, "\nPending follow changes (JSON):\n")
	if !ok {
		return ""
	}
	line, _, _ := strings.Cut(pending, "\n")
	var follows []TickSubscription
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

func demoTurnFiles(results map[string]bool, output string, fileOnly bool) *model.Response {
	const first = "turn-first.txt"
	const second = "turn-second.txt"
	link := strings.TrimPrefix(output, "File attached: ")
	var content model.ResponseContent
	var call model.ToolCallContent
	switch {
	case !results["demo-file-write-first"]:
		call = model.ToolCallContent{ToolCallID: "demo-file-write-first", ToolName: "bash", Input: `{"command":"printf first > ` + first + `"}`}
	case !results["demo-file-send-first"]:
		call = demoToolCall("demo-file-send-first", "file_send", `{"path":"`+first+`"}`)
	case !results["demo-file-write-second"]:
		if !fileOnly {
			content = append(content, model.TextContent{Text: "First file " + link})
		}
		call = model.ToolCallContent{ToolCallID: "demo-file-write-second", ToolName: "bash", Input: `{"command":"printf second > ` + second + `"}`}
	case !results["demo-file-send-second"]:
		call = demoToolCall("demo-file-send-second", "file_send", `{"path":"`+second+`"}`)
	default:
		if fileOnly {
			return demoText("")
		}
		return demoText("Second file " + link)
	}
	return &model.Response{Content: append(content, call), FinishReason: model.FinishReasonToolCalls}
}

func demoQuestions(body string, results map[string]bool) *model.Response {
	const color = `{"id":"color","text":"Which color would you like?","options":["Blue","Green","Orange"],"option_descriptions":["Keep the default color scheme","Use the green color scheme","Use the orange color scheme"],"recommended":"Blue"}`
	const preference = `{"id":"preference","text":"Describe your preference."}`
	name := tool.AsyncQuestionTool
	if strings.Contains(body, "SYNC") && !strings.Contains(body, "ASYNC") {
		name = tool.QuestionTool
	}
	ask := func(id, input string) *model.Response {
		return &model.Response{
			Content:      model.ResponseContent{demoToolCall(id, name, input)},
			FinishReason: model.FinishReasonToolCalls,
		}
	}
	switch {
	case strings.Contains(body, "QUESTION_UI_TEST MULTI") && !results["demo-one"]:
		return &model.Response{Content: model.ResponseContent{
			demoToolCall("demo-one", tool.QuestionTool, `{"questions":[`+color+`,`+preference+`]}`),
			demoToolCall("demo-two", tool.QuestionTool, `{"questions":[{"id":"color","text":"Which editor do you use?","options":["VS Code","Neovim"]}]}`),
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
		return demoText("The demo questions are complete.")
	}
}

func demoConversationTitle(ctx context.Context, call model.Call) (*model.Response, error) {
	if len(call.Prompt) != 2 || len(call.Prompt[1].Content) != 1 {
		return nil, ErrInvalid
	}
	text, ok := model.AsMessagePart[model.TextPart](call.Prompt[1].Content[0])
	var input conversationTitleInput
	if !ok || json.Unmarshal([]byte(text.Text), &input) != nil {
		return nil, ErrInvalid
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
	result, err := json.Marshal(conversationTitleResult{Title: string(title[:min(len(title), conversationTitleLimit)])})
	if err != nil {
		return nil, err
	}
	return &model.Response{
		Content: model.ResponseContent{model.ToolCallContent{
			ToolCallID: "demo-title", ToolName: conversationTitleTool, Input: string(result),
		}},
		FinishReason: model.FinishReasonToolCalls,
	}, nil
}

func demoSummaryRequest(call model.Call) bool {
	if len(call.Prompt) < 2 || len(call.Tools) != 0 {
		return false
	}
	last := call.Prompt[len(call.Prompt)-1]
	if last.Role != model.MessageRoleUser || len(last.Content) != 1 {
		return false
	}
	instructions, ok := model.AsMessagePart[model.TextPart](last.Content[0])
	return ok && instructions.Text == prompt.Default("compact")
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
	return demoText("Compacted the demo conversation context."), nil
}

func demoInboxMessageID(text string) string {
	header, _, ok := parseMessageHeader(text)
	if !ok || header.channel != "internal" || header.event != AutomationInbox {
		return ""
	}
	return header.inboxMessageID
}

func splitDemoInput(text string) (body, channel, event string) {
	header, body, ok := parseMessageHeader(text)
	if !ok {
		return text, "", ""
	}
	for _, prompt := range []string{conversationLookupPrompt, deviceLookupPrompt} {
		if prefix, rest, found := strings.Cut(body, prompt); found {
			references, _, _ := strings.Cut(rest, "\n")
			if json.Valid([]byte(references)) {
				body = prefix + rest[len(references):]
			}
		}
	}
	return body, header.channel, header.event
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
			return channel == "internal" && event == personalAgentNameChangedEvent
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

func demoText(text string) *model.Response {
	return &model.Response{Content: model.ResponseContent{model.TextContent{Text: text}}, FinishReason: model.FinishReasonStop}
}

func (d Demo) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	response, err := d.Generate(ctx, call)
	if err != nil {
		return nil, err
	}
	return func(yield func(model.StreamPart) bool) {
		for _, part := range response.Content {
			switch item := part.(type) {
			case model.TextContent:
				if !yield(model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "text"}) ||
					!streamDemoText(ctx, item.Text, yield) ||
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

func (Demo) GenerateObject(context.Context, model.ObjectCall) (*model.ObjectResponse, error) {
	return nil, errors.New("object generation is unavailable in demo mode")
}
func (Demo) StreamObject(context.Context, model.ObjectCall) (model.ObjectStreamResponse, error) {
	return nil, errors.New("object generation is unavailable in demo mode")
}
