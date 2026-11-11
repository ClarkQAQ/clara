package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"clara-code/pkg/model"
)

type Demo struct{}

func (Demo) Provider() string { return "fixture" }
func (Demo) Model() string    { return "demo" }

func (Demo) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if response, ok := demoManagement(call); ok {
		return response, nil
	}
	var last string
	var ranTool bool
	toolResults := make(map[string]bool)
	for _, message := range call.Prompt {
		if message.Role == model.MessageRoleTool {
			ranTool = true
			for _, part := range message.Content {
				if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
					toolResults[result.ToolCallID] = true
				}
			}
		}
		if !demoInput(message) {
			continue
		}
		ranTool = false
		clear(toolResults)
		for _, part := range message.Content {
			if text, ok := model.AsMessagePart[model.TextPart](part); ok {
				last = text.Text
			}
		}
	}
	if strings.HasPrefix(last, "是的，实施此计划\n\nImplement the following approved plan:") {
		return demoText("已实施演示计划。"), nil
	}
	if strings.Contains(last, "PLAN_TEST") {
		if !toolResults["demo-plan-list"] {
			return &model.Response{Content: model.ResponseContent{
				model.TextContent{Text: "先检查工作空间。"},
				model.ToolCallContent{ToolCallID: "demo-plan-list", ToolName: "list", Input: `{"path":"/"}`},
				model.ToolCallContent{ToolCallID: "demo-plan-stat", ToolName: "stat", Input: `{"path":"/"}`},
			}, FinishReason: model.FinishReasonToolCalls}, nil
		}
		if strings.Contains(last, "ASK") && !toolResults["demo-plan-question"] {
			return &model.Response{Content: model.ResponseContent{
				model.ToolCallContent{ToolCallID: "demo-plan-question", ToolName: "request_user_input",
					Input: `{"questions":[{"id":"check","text":"健康检查要返回什么？","options":["简单状态","服务详情"]}]}`},
			}, FinishReason: model.FinishReasonToolCalls}, nil
		}
		return demoText("可以按下面的步骤实施。\n\n<proposed_plan>\n# 添加健康检查\n\n## 目标\n提供服务健康状态。\n\n## 实现\n添加健康检查端点。\n\n## 验证\n检查响应状态与正文。\n</proposed_plan>"), nil
	}
	if strings.Contains(last, "TIMELINE_LIVE_TEST") && ranTool {
		timer := time.NewTimer(2300 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if strings.Contains(last, "SLOW_TEST") {
		timer := time.NewTimer(800 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if (strings.Contains(last, "TOOL_TEST") || strings.Contains(last, "TIMELINE_LIVE_TEST")) && !ranTool {
		command := "printf sandbox"
		if strings.Contains(last, "TIMELINE_LIVE_TEST") {
			command += `; printf '\n%s\n' '` + strings.Repeat("x", 800) + `'; printf '` + strings.Repeat(`sandbox log line\n`, 24) + `'`
		}
		input, _ := json.Marshal(map[string]string{"cmd": command})
		return &model.Response{Content: model.ResponseContent{
			model.TextContent{Text: "正在验证账号沙盒"},
			model.ToolCallContent{ToolCallID: "demo-shell", ToolName: "exec_command", Input: string(input)},
		}, FinishReason: model.FinishReasonToolCalls}, nil
	}
	for _, info := range call.Tools {
		if info.GetName() == "message_send" {
			if toolResults["demo-send"] {
				return demoText(""), nil
			}
			channel := "web"
			if strings.HasPrefix(last, "[channel=") {
				channel = strings.SplitN(strings.TrimPrefix(last, "[channel="), " ", 2)[0]
			}
			if channel == "internal" {
				channel = "web"
			}
			body := last
			if strings.HasPrefix(body, "[channel=") {
				_, body, _ = strings.Cut(body, "\n")
			}
			input, _ := json.Marshal(SendOutput{Channel: channel, Text: "Clara 演示回复：" + body})
			return &model.Response{Content: model.ResponseContent{model.ToolCallContent{ToolCallID: "demo-send", ToolName: "message_send", Input: string(input)}}, FinishReason: model.FinishReasonToolCalls}, nil
		}
	}
	return demoText("Clara 演示回复：" + last), nil
}

func demoInput(message model.Message) bool {
	return message.Role == model.MessageRoleUser && (message.Metadata == nil || message.Metadata.Kind != "context")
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
