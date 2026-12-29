package main

import (
	"context"
	"fmt"
	"log"

	"clara/examples/internal/demo"
	"clara/pkg/core"
	"clara/pkg/tool/files"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/memory"
)

func main() {
	ctx := context.Background()
	storage := memory.New()
	if _, err := storage.WriteFile(ctx, "/hello.txt", []byte("Hello from memory."), fs.WriteOptions{}); err != nil {
		log.Fatal(err)
	}
	read := files.New(storage).Read()
	engine := core.NewAgent(demo.Model{Reply: demo.ToolThenText("read", `{"path":"hello.txt"}`)}, core.WithTools(read))
	result, err := engine.Generate(ctx, core.AgentCall{Prompt: "Read hello.txt"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Response.Content.Text())
}
