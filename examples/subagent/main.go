package main

import (
	"context"
	"fmt"
	"log"

	"clara/examples/internal/demo"
	"clara/pkg/core"
	"clara/pkg/tool/subagent"
)

func main() {
	ctx := context.Background()
	manager := subagent.NewManager(func(context.Context, subagent.Spec, *subagent.Scope) (subagent.Setup, error) {
		return subagent.Setup{Model: demo.Model{Reply: demo.Static("Child confirmed the task result.")}}, nil
	}, 4, 3)
	scope := manager.Scope(ctx, "", subagent.ScopeOptions{})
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
	engine := core.NewAgent(model, core.WithTools(subagent.Tools(scope, true)...))
	result, err := engine.Generate(ctx, core.AgentCall{Prompt: "Delegate the review."})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Response.Content.Text())
}
