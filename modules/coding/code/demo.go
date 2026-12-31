package coding

import (
	"context"
	"errors"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type DemoModel struct{}

func (DemoModel) Provider() string { return "demo" }
func (DemoModel) Model() string    { return "demo" }

func (DemoModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if model.IsSuggestion(ctx) {
		if n := len(call.Prompt); n >= 2 && strings.Contains(session.Text(call.Prompt[n-2]), "你好") {
			return demoText("帮我介绍一下这个项目"), nil
		}
		return demoText("Show me the next steps"), nil
	}
	for _, item := range call.ScriptTools {
		if item.GetName() == "clara__verification__report" {
			report := model.ToolCallContent{ToolCallID: "demo-verification", ToolName: "codemode",
				Input: `{"code":"return await tools.clara__verification__report({status:'passed', evidence:'Demo delivery checked.'})"}`}
			return demoResponse(report, model.FinishReasonToolCalls), nil
		}
	}
	var last string
	for _, message := range call.Prompt {
		text := session.Text(message)
		if message.Role == model.MessageRoleUser && (message.Metadata == nil || message.Metadata.Kind != "context") && !strings.HasPrefix(text, "# Current workspace state") {
			last = text
		}
	}
	if strings.HasPrefix(last, prompt.Default("compact")) {
		return demoText("Earlier conversation summarized."), nil
	}
	if strings.Contains(last, "CANCEL_SLOW_TURN") {
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	switch strings.TrimSpace(last) {
	case "你好":
		return demoText("你好！有什么可以帮你的吗？喵~"), nil
	case "":
		return demoText("Ready to help."), nil
	default:
		return demoText("Demo response: " + last), nil
	}
}

func demoText(text string) *model.Response {
	return demoResponse(model.TextContent{Text: text}, model.FinishReasonStop)
}

func demoResponse(content model.Content, reason model.FinishReason) *model.Response {
	return &model.Response{Content: model.ResponseContent{content}, FinishReason: reason,
		Usage: model.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}}
}

func (d DemoModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	response, err := d.Generate(ctx, call)
	if err != nil {
		return nil, err
	}
	return func(yield func(model.StreamPart) bool) {
		const id = "demo"
		for _, item := range response.Content {
			switch content := item.(type) {
			case model.ToolCallContent:
				if !yield(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: content.ToolCallID,
					ToolCallName: content.ToolName, ToolCallInput: content.Input}) {
					return
				}
			case model.TextContent:
				if !yield(model.StreamPart{Type: model.StreamPartTypeTextStart, ID: id}) {
					return
				}
				for _, r := range content.Text {
					if ctx.Err() != nil || !yield(model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: id, Delta: string(r)}) {
						return
					}
				}
				if !yield(model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: id}) {
					return
				}
			}
		}
		yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: response.FinishReason, Usage: response.Usage})
	}, nil
}

func (DemoModel) GenerateObject(context.Context, model.ObjectCall) (*model.ObjectResponse, error) {
	return nil, errors.New("demo model supports text only")
}

func (DemoModel) StreamObject(context.Context, model.ObjectCall) (model.ObjectStreamResponse, error) {
	return nil, errors.New("demo model supports text only")
}
