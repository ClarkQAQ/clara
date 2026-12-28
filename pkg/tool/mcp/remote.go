package mcp

import (
	"context"
	"encoding/json"
	"net/http"

	"clara/pkg/tool"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Remote keeps a tools-only session independent of catalog discovery.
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
	httpClient := &http.Client{Transport: remoteTransport{headerTransport{base: http.DefaultTransport, headers: headers}, lifetime}}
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

func (r *Remote) Tools(ctx context.Context) ([]tool.MCPTool, error) {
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
