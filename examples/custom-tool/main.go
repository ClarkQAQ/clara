package main

import (
	"context"
	"fmt"
	"log"

	"clara/examples/internal/demo"
	"clara/pkg/core"
	modelapi "clara/pkg/model"
)

func main() {
	type input struct {
		Name string `json:"name"`
	}
	hello := modelapi.NewAgentTool("hello", "Greet the named person.", func(_ context.Context, in input, _ modelapi.ToolCall) (modelapi.ToolResponse, error) {
		return modelapi.NewTextResponse("Hello " + in.Name), nil
	})
	model := demo.Model{Reply: demo.ScriptThenText(`return await tools.hello({name: "Clara Core"})`)}
	result, err := core.NewAgent(model, core.WithTools(hello)).Generate(context.Background(), core.AgentCall{Prompt: "Use hello"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Response.Content.Text())
}
