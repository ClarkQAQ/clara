package main

import (
	"context"
	"fmt"
	"log"

	"clara/examples/internal/demo"
	"clara/pkg/core"
	"clara/pkg/tool"
)

func main() {
	ctx := context.Background()
	manager := tool.NewTaskManager(func(context.Context, tool.TaskSpec, *tool.TaskScope) (tool.TaskSetup, error) {
		return tool.TaskSetup{Model: demo.Model{Reply: demo.Static("Child confirmed the task result.")}}, nil
	}, 4, 3)
	scope := manager.Scope(ctx, "", tool.ScopeOptions{})
	defer func() {
		if err := scope.Close(ctx); err != nil {
			log.Print(err)
		}
	}()
	model := demo.Model{Reply: demo.ScriptThenText(`
const review = await tools.clara__subagent__spawn({
  name: "check", role: "reviewer", task: "Check the result.", tools: [], once: true
})
return review.text ?? review.error`)}
	engine := core.NewAgent(model, core.WithTools(tool.SubagentTools(scope, true)...))
	result, err := engine.Generate(ctx, core.AgentCall{Prompt: "Delegate the review."})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Response.Content.Text())
}
