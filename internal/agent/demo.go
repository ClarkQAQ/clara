package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type Demo struct{}

func (Demo) Provider() string { return "fixture" }
func (Demo) Model() string    { return "demo" }

func (Demo) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	for _, item := range call.Tools {
		if item.GetName() == "report_verification" {
			return demoText(`{"status":"passed","evidence":"Demo delivery checked."}`), nil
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
	var last string
	var lastToolOutput string
	var ranTool bool
	var approved bool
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
		ranTool = false
		lastToolOutput = ""
		clear(toolResults)
		for _, part := range message.Content {
			if text, ok := model.AsMessagePart[model.TextPart](part); ok {
				last = text.Text
			}
		}
	}
	body, channel, _ := splitDemoInput(last)
	for _, info := range call.Tools {
		if info.GetName() == reportTickToolName {
			return demoHeartbeat(body, lastToolOutput, toolResults), nil
		}
	}
	if response := demoCalendar(call.Tools, body, channel, lastToolOutput, toolResults); response != nil {
		return response, nil
	}
	if body == "ULTRA_THREAD_TEST" {
		var action model.ToolCallContent
		switch {
		case !toolResults["delegate"]:
			action = model.ToolCallContent{ToolCallID: "delegate", ToolName: "spawn_agent", Input: `{"task_name":"client","display_name":"Client","role":"general","message":"Create the demo client file."}`}
		case !toolResults["collect"]:
			action = model.ToolCallContent{ToolCallID: "collect", ToolName: "wait_agent", Input: `{"target":"client","timeout_ms":10000}`}
		case !toolResults["follow"]:
			action = model.ToolCallContent{ToolCallID: "follow", ToolName: "followup_task", Input: `{"target":"client","message":"TOOL_TEST SLOW_TEST Check the client output."}`}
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
	if body == "ULTRA_TEAM_TEST" && !ranTool {
		return &model.Response{Content: model.ResponseContent{
			model.ToolCallContent{ToolCallID: "backend", ToolName: "spawn_agent", Input: `{"task_name":"backend","display_name":"Backend","role":"general","message":"SLOW_TEST Review the shared workspace."}`},
			model.ToolCallContent{ToolCallID: "backend-message", ToolName: "send_message", Input: `{"target":"backend","message":"TOOL_TEST Check the command output."}`},
			model.ToolCallContent{ToolCallID: "frontend", ToolName: "spawn_agent", Input: `{"task_name":"frontend","display_name":"Frontend","role":"explorer","message":"Inspect the UI files."}`},
			model.ToolCallContent{ToolCallID: "integration", ToolName: "spawn_agent", Input: `{"task_name":"integration","display_name":"Integration","role":"reviewer","message":"Verify the integration."}`},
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
			model.ToolCallContent{ToolCallID: "demo-plan-complete", ToolName: "update_plan",
				Input: `{"plan":[{"step":"Implement and check the demo plan","status":"completed"}],"status":"completed","summary":"Verified the demo plan."}`},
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
				model.ToolCallContent{ToolCallID: "demo-plan-list", ToolName: "list", Input: `{"path":"/"}`},
				model.ToolCallContent{ToolCallID: "demo-plan-stat", ToolName: "stat", Input: `{"path":"/"}`},
			}, FinishReason: model.FinishReasonToolCalls}, nil
		}
		if strings.Contains(body, "ASK") && !toolResults["demo-plan-question"] {
			input := `{"questions":[{"id":"check","text":"What should the health check return?","options":["Basic status","Service details"]}]}`
			if strings.Contains(body, "ASYNC") {
				input = `{"timeout_ms":80,` + input[1:]
			}
			return &model.Response{Content: model.ResponseContent{
				model.ToolCallContent{ToolCallID: "demo-plan-question", ToolName: "request_user_input",
					Input: input},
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
		input, _ := json.Marshal(map[string]string{"cmd": command})
		return &model.Response{Content: model.ResponseContent{
			model.TextContent{Text: "Checking the account sandbox"},
			model.ToolCallContent{ToolCallID: "demo-shell", ToolName: "exec_command", Input: string(input)},
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	if body == "CLARA_REACTION_TEST" && channel == "web" && !toolResults["demo-react"] {
		for _, info := range call.Tools {
			if info.GetName() != "message_react" {
				continue
			}
			header, _, ok := parseMessageHeader(last)
			if !ok {
				return nil, errors.New("fixture reaction is missing a message reference")
			}
			input, _ := json.Marshal(map[string]string{"message_id": header.id, "emoji": "👍"})
			return &model.Response{Content: model.ResponseContent{model.ToolCallContent{
				ToolCallID: "demo-react", ToolName: "message_react", Input: string(input),
			}}, FinishReason: model.FinishReasonToolCalls}, nil
		}
	}
	for _, info := range call.Tools {
		if info.GetName() == "message_send" {
			if toolResults["demo-send"] {
				return demoText(""), nil
			}
			if channel == "" || channel == "internal" {
				channel = "web"
			}
			input, _ := json.Marshal(SendOutput{Channel: channel, Text: "Demo reply: " + body})
			return &model.Response{Content: model.ResponseContent{model.ToolCallContent{ToolCallID: "demo-send", ToolName: "message_send", Input: string(input)}}, FinishReason: model.FinishReasonToolCalls}, nil
		}
	}
	return demoText("Demo reply: " + body), nil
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
			call = model.ToolCallContent{ToolCallID: send, ToolName: "message_send",
				Input: `{"channel":"web","text":"Heartbeat fixture message."}`}
			break
		}
		input, _ := json.Marshal(map[string]any{"summary": "Reviewed the heartbeat fixture.",
			"checked_follow_ids": []string{follow}})
		call = model.ToolCallContent{ToolCallID: report, ToolName: reportTickToolName, Input: string(input)}
	case !results[search]:
		call = model.ToolCallContent{ToolCallID: search, ToolName: "message_search", Input: `{"scope":"all","feedback":"rated","limit":5}`}
	default:
		var page SearchPage
		if json.Unmarshal([]byte(lastOutput), &page) != nil || len(page.Messages) == 0 {
			return demoText("")
		}
		call = model.ToolCallContent{ToolCallID: report, ToolName: reportTickToolName,
			Input: `{"summary":"Reviewed recent conversations and reply feedback."}`}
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
		call = model.ToolCallContent{ToolCallID: "demo-file-write-first", ToolName: "exec_command", Input: `{"cmd":"printf first > ` + first + `"}`}
	case !results["demo-file-send-first"]:
		call = model.ToolCallContent{ToolCallID: "demo-file-send-first", ToolName: "file_send", Input: `{"path":"` + first + `"}`}
	case !results["demo-file-write-second"]:
		if !fileOnly {
			content = append(content, model.TextContent{Text: "First file " + link})
		}
		call = model.ToolCallContent{ToolCallID: "demo-file-write-second", ToolName: "exec_command", Input: `{"cmd":"printf second > ` + second + `"}`}
	case !results["demo-file-send-second"]:
		call = model.ToolCallContent{ToolCallID: "demo-file-send-second", ToolName: "file_send", Input: `{"path":"` + second + `"}`}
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
	ask := func(id, input string) *model.Response {
		return &model.Response{
			Content:      model.ResponseContent{model.ToolCallContent{ToolCallID: id, ToolName: "request_user_input", Input: input}},
			FinishReason: model.FinishReasonToolCalls,
		}
	}
	switch {
	case strings.Contains(body, "QUEUE_HOLD_TEST") && !results["demo-queue-hold"]:
		return ask("demo-queue-hold", `{"timeout_ms":60000,"questions":[`+color+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST SYNC") && !results["demo-question-group"]:
		return ask("demo-question-group", `{"questions":[`+color+`,`+preference+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST GROUP") && !results["demo-question-group"]:
		return ask("demo-question-group", `{"timeout_ms":80,"questions":[`+color+`,`+preference+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST ASYNC") && !results["demo-question-color"]:
		return ask("demo-question-color", `{"timeout_ms":80,"questions":[`+color+`]}`)
	case strings.Contains(body, "QUESTION_UI_TEST ASYNC") && !results["demo-question-preference"]:
		return ask("demo-question-preference", `{"timeout_ms":80,"questions":[`+preference+`]}`)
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

func splitDemoInput(text string) (body, channel, event string) {
	header, body, ok := parseMessageHeader(text)
	if !ok {
		return text, "", ""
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
					!yield(model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "text", Delta: item.Text}) ||
					!yield(model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "text"}) {
					return
				}
			case model.ToolCallContent:
				if !yield(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: item.ToolCallID, ToolCallName: item.ToolName, ToolCallInput: item.Input}) {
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
