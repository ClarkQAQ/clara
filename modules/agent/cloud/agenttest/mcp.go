package agenttest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"clara/internal/selected/channels/cloud/tools"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func McpFixture(t *testing.T, sse bool) (toolchannel.Channel, *atomic.Int32) {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "maps", Version: "1"}, &sdk.ServerOptions{PageSize: 1})
	var count atomic.Int32
	cfg := toolchannel.Channel{Name: "地图", Kind: "mcp", Provider: "mcp", Enabled: true, Price: "5", Secret: `{"Authorization":"test"}`, MCPTransport: "streamable_http"}
	for _, name := range []string{"locations", "route", "weather", "broken", "empty"} {
		sdk.AddTool(server, &sdk.Tool{Name: name}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
			count.Add(1)
			out := &sdk.CallToolResult{IsError: name == "broken"}
			if name != "empty" {
				out.Content = []sdk.Content{&sdk.TextContent{Text: "called " + name}}
			}
			return out, nil, nil
		})
		cfg.MCPTools = append(cfg.MCPTools, toolchannel.MCPTool{Name: name, ReadOnly: name != "empty", Enabled: true, Price: map[string]string{"route": "20", "weather": "0"}[name], InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	}
	for _, name := range []string{"alpha", "beta"} {
		server.AddResource(&sdk.Resource{Name: name, URI: "maps://" + name}, func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
			return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: req.Params.URI, Text: "data " + name}, {URI: req.Params.URI, Blob: []byte{1, 2, 3}, MIMEType: "application/octet-stream"}}}, nil
		})
		server.AddPrompt(&sdk.Prompt{Name: name}, func(ctx context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
			return &sdk.GetPromptResult{Messages: []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: "prompt " + name}}}}, nil
		})
	}
	get := func(*http.Request) *sdk.Server { return server }
	var handler http.Handler = sdk.NewStreamableHTTPHandler(get, nil)
	if sse {
		handler = sdk.NewSSEHandler(get, nil)
		cfg.MCPTransport = "sse"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "test" {
			t.Error("missing stored credential")
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg.Endpoint = srv.URL
	return cfg, &count
}

func WriteToolStep(w http.ResponseWriter, protocol string, step int32, name, args string) {
	w.Header().Set("Content-Type", "text/event-stream")
	id := fmt.Sprintf("call_%d", step)
	if protocol == "completions" {
		finish, delta := "stop", `{"content":"Done."}`
		if name != "" {
			finish = "tool_calls"
			delta = fmt.Sprintf(`{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]}`, id, name, args)
		}
		fmt.Fprintf(w, "data: "+`{"id":"chatcmpl_mcp","model":"fixture","choices":[{"index":0,"delta":%s,"finish_reason":%q}]}`+"\n\ndata: [DONE]\n\n", delta, finish)
		return
	}
	item := `{"id":"msg_mcp","type":"message","role":"assistant","content":[{"type":"output_text","text":"Done."}]}`
	if name != "" {
		item = fmt.Sprintf(`{"id":"fc_%s","call_id":%q,"type":"function_call","name":%q,"arguments":%q}`, id, id, name, args)
		for _, event := range []string{"added", "done"} {
			fmt.Fprintf(w, "data: "+`{"type":"response.output_item.%s","output_index":0,"item":%s}`+"\n\n", event, item)
		}
	} else {
		fmt.Fprint(w, "data: "+`{"type":"response.output_text.delta","item_id":"msg_mcp","delta":"Done."}`+"\n\n")
	}
	fmt.Fprintf(w, "data: "+`{"type":"response.completed","response":{"id":"resp_mcp","object":"response","model":"fixture","status":"completed","output":[%s]}}`+"\n\n", item)
}
