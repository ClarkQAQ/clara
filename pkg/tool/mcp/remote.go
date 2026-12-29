package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/httputil"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Remote keeps a service session independent of catalog discovery.
type Remote struct {
	session *sdk.ClientSession
	cancel  context.CancelFunc
}

// The SDK may send a detached cancellation notification and attempt a
// protocol fallback after a failed discovery. Do not start another request
// on a session whose handshake has already timed out.
type remoteTransport struct {
	headerTransport
	lifetime context.Context
}

func (t remoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.lifetime.Err(); err != nil {
		return nil, err
	}
	return t.headerTransport.RoundTrip(req)
}

func DialRemote(ctx context.Context, endpoint string, headers map[string]string, sse bool) (*Remote, error) {
	client := sdk.NewClient(&sdk.Implementation{Name: "clara-core", Version: "dev"}, &sdk.ClientOptions{Capabilities: &sdk.ClientCapabilities{}})
	// The legacy SSE GET lives until Close, beyond the caller's handshake deadline.
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	httpClient := &http.Client{Transport: remoteTransport{headerTransport{base: httputil.Transport(), headers: headers}, lifetime}}
	var transport sdk.Transport = &sdk.StreamableClientTransport{Endpoint: endpoint, HTTPClient: httpClient, DisableStandaloneSSE: true, MaxEventSize: -1}
	if sse {
		transport = &sdk.SSEClientTransport{Endpoint: endpoint, HTTPClient: httpClient, MaxEventSize: -1}
	}
	stop := context.AfterFunc(ctx, cancel)
	session, err := client.Connect(lifetime, transport, nil)
	stop()
	if err != nil || ctx.Err() != nil {
		cancel()
		if session != nil {
			_ = session.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return &Remote{session: session, cancel: cancel}, nil
}

func (r *Remote) Tools(ctx context.Context) ([]Tool, error) {
	return listTools(ctx, r.session, "")
}

func (r *Remote) Call(ctx context.Context, name string, arguments json.RawMessage) (tool.Result, error) {
	result, err := r.session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return tool.Result{}, err
	}
	return toolResult(name, result)
}

func (r *Remote) Close() error {
	defer r.cancel()
	return r.session.Close()
}

func listResources(ctx context.Context, client *sdk.ClientSession, server string) ([]Resource, error) {
	var out []Resource
	for item, err := range client.Resources(ctx, nil) {
		if err != nil {
			return nil, err
		}
		out = append(out, Resource{Server: server, URI: item.URI, Name: item.Name, Title: item.Title, Description: item.Description, MIMEType: item.MIMEType})
	}
	return out, nil
}

func listPrompts(ctx context.Context, client *sdk.ClientSession, server string) ([]Prompt, error) {
	var out []Prompt
	for item, err := range client.Prompts(ctx, nil) {
		if err != nil {
			return nil, err
		}
		prompt := Prompt{Server: server, Name: item.Name, Title: item.Title, Description: item.Description}
		for _, arg := range item.Arguments {
			prompt.Arguments = append(prompt.Arguments, arg.Name)
		}
		out = append(out, prompt)
	}
	return out, nil
}

func (r *Remote) ListResources(ctx context.Context, server string) ([]Resource, error) {
	return listResources(ctx, r.session, server)
}
func (r *Remote) ReadResource(ctx context.Context, _ string, uri string) (ResourceContent, error) {
	return readResource(ctx, r.session, uri)
}
func (r *Remote) ListPrompts(ctx context.Context, server string) ([]Prompt, error) {
	return listPrompts(ctx, r.session, server)
}
func (r *Remote) GetPrompt(ctx context.Context, _ string, name string, args map[string]string) (string, error) {
	return getPrompt(ctx, r.session, name, args)
}

func (r *Remote) Helper(ctx context.Context, server, method string, args json.RawMessage) (tool.Result, error) {
	for _, item := range Helpers(server, r, func(name string) string { return name }) {
		if item.Info().Name == method {
			return item.Run(ctx, model.ToolCall{Name: method, Input: string(args)})
		}
	}
	return tool.Result{}, errors.New("unknown MCP helper")
}
