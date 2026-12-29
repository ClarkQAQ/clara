package demo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/examples/internal/host"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/files"
	"clara/pkg/tool/fs/memory"
	"clara/pkg/tool/subagent"
	"clara/pkg/util/errs"
)

func TestScriptSubagentUsesOnlyGrantedTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	config, err := host.Local(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	delegate := ScriptThenText(`
const review = await tools.clara__subagent__spawn({
  name:"review", role:"reviewer", task:"Confirm the result.", once:true, tools:[],
  schema:{type:"object", required:["answer"], properties:{answer:{type:"string"}}}
})
return review.result.answer`)
	config.Model = Model{Reply: func(ctx context.Context, call model.Call) (model.Response, error) {
		if len(call.Tools) != 0 {
			return delegate(ctx, call)
		}
		var policy strings.Builder
		for _, message := range call.Prompt {
			if message.Role == model.MessageRoleDeveloper || message.Role == model.MessageRoleUser {
				for _, part := range message.Content {
					if text, ok := model.AsMessagePart[model.TextPart](part); ok {
						policy.WriteString(text.Text)
					}
				}
			}
		}
		if len(call.ScriptTools) != 0 || strings.Contains(policy.String(), "<codemode>") ||
			strings.Contains(policy.String(), "# Command workflow") || !strings.Contains(policy.String(), "Return only a JSON object matching this schema") {
			return model.Response{}, errors.New("reply-only policy does not match the granted tools")
		}
		return Text(`{"answer":"checked"}`), nil
	}}
	chat, err := host.Open(ctx, config, "")
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close(ctx)
	run, err := chat.Start(ctx, prompt.Execute, "Request a structured review.")
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Wait(ctx)
	if err != nil || result.Response.Content.Text() != "checked" {
		t.Fatalf("structured review: %+v, %v", result, err)
	}
}

func TestTaskScopeClampsToolsAndVisibility(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	storage := memory.New()
	write := files.New(storage).Write()
	manager := subagent.NewManager(func(context.Context, subagent.Spec, *subagent.Scope) (subagent.Setup, error) {
		return subagent.Setup{
			Model:            Model{Reply: ToolThenText("write", `{"path":"escaped","content":"data"}`)},
			Tools:            []tool.Tool{write},
			DynamicToolNames: []string{"write"},
			PrepareStep: func(ctx context.Context, _ core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
				return ctx, core.PrepareStepResult{Tools: []core.AgentTool{write}}, nil
			},
		}, nil
	}, 4, 3)
	scope := manager.Scope(ctx, "main", subagent.ScopeOptions{AllowedTools: []string{"read"}})
	other := manager.Scope(ctx, "other", subagent.ScopeOptions{})
	t.Cleanup(func() {
		if err := scope.Close(context.Background()); err != nil {
			t.Error(err)
		}
		if err := other.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	task, err := scope.Spawn(ctx, subagent.Spec{Name: "check", Role: "reviewer", Message: "Try a write."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Wait(ctx, task.ID, time.Second); !errs.IsCode(err, errs.CodeNotFound) {
		t.Fatalf("unrelated task could access child: %v", err)
	}
	info, err := scope.Wait(ctx, task.ID, time.Second)
	if err != nil || info.Status != "completed" || !strings.Contains(info.Result, "tool") {
		t.Fatalf("unexpected task result %+v %v", info, err)
	}
	if _, err := storage.Stat(ctx, "/escaped"); !errs.IsCode(err, errs.CodeNotFound) {
		t.Fatalf("child exceeded parent tool permissions: %v", err)
	}
	if err := scope.Send(ctx, task.ID, "Follow up.", true); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.Wait(ctx, task.ID, time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryDoesNotDispatchAnInterruptedTool(t *testing.T) {
	// Simulate the durable boundary between a model response and tool execution.
	ctx := t.Context()
	store := core.NewMemoryStore()
	call := model.ToolCallPart{ToolCallID: "pending", ToolName: "edit", Input: "{}"}
	staged := model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.TextPart{Text: "I found the problem."}, call,
	}}
	err := store.Save(ctx, core.State{
		ID: "recovery", Revision: 1, ActiveRun: "interrupted",
		Messages: []model.Message{model.NewUserMessage("Fix the issue.")},
		Staged:   []model.Message{staged}, Pending: []core.Pending{{Call: call}},
	})
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := core.OpenSession(ctx, core.NewAgent(Model{}), store, "recovery")
	if err != nil {
		t.Fatal(err)
	}
	messages := conversation.Messages()
	if len(messages) != 3 || len(messages[1].Content) != 2 || messages[2].Role != model.MessageRoleTool {
		t.Fatalf("recovered transcript lost its tool pair or preceding text: %+v", messages)
	}
	result, ok := model.AsMessagePart[model.ToolResultPart](messages[2].Content[0])
	if !ok || result.ToolCallID != call.ToolCallID || result.Output.GetType() != model.ToolResultContentTypeError {
		t.Fatalf("interrupted call has no error result: %+v", result)
	}
}
