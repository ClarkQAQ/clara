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
	type input struct {
		Name string `json:"name"`
	}
	hello := tool.Func(tool.Definition{Name: "hello", Description: "Greet the named person.", OutputSchema: tool.TextSchema()}, func(_ context.Context, in input) (tool.Result, error) {
		return tool.TextResult("Hello " + in.Name), nil
	})
	model := demo.Model{Reply: demo.ScriptThenText(`return await tools.hello({name: "Clara Core"})`)}
	result, err := core.NewAgent(model, core.WithTools(hello)).Generate(context.Background(), core.AgentCall{Prompt: "Use hello"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Response.Content.Text())
}
