package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/tool/mcp"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRemoteToolsOnly(t *testing.T) {
	for _, sse := range []bool{false, true} {
		for _, auth := range []bool{false, true} {
			t.Run(fmt.Sprintf("sse=%t/auth=%t", sse, auth), func(t *testing.T) {
				server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, &sdk.ServerOptions{PageSize: 1})
				for _, name := range []string{"echo", "empty", "broken"} {
					sdk.AddTool(server, &sdk.Tool{Name: name, Description: name, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}}, func(_ context.Context, _ *sdk.CallToolRequest, in echoInput) (*sdk.CallToolResult, any, error) {
						result := &sdk.CallToolResult{IsError: name == "broken"}
						if name == "echo" {
							result.Content = []sdk.Content{&sdk.TextContent{Text: in.Text}}
						}
						return result, nil, nil
					})
				}
				server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
					return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
						if strings.HasPrefix(method, "resources/") || strings.HasPrefix(method, "prompts/") {
							t.Errorf("unexpected discovery %s", method)
						}
						return next(ctx, method, req)
					}
				})
				get := func(*http.Request) *sdk.Server { return server }
				var handler http.Handler = sdk.NewStreamableHTTPHandler(get, nil)
				if sse {
					handler = sdk.NewSSEHandler(get, nil)
				}
				var headers map[string]string
				if auth {
					headers = map[string]string{"X-Token": "test"}
				}
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("X-Token") != headers["X-Token"] {
						t.Errorf("missing header on %s", r.Method)
						w.WriteHeader(401)
						return
					}
					handler.ServeHTTP(w, r)
				}))
				defer upstream.Close()
				ctx, cancel := context.WithCancel(t.Context())
				remote, err := mcp.DialRemote(ctx, upstream.URL, headers, sse)
				cancel()
				if err != nil {
					t.Fatal(err)
				}
				defer remote.Close()
				items, err := remote.Tools(t.Context())
				if err != nil || len(items) != 3 || !items[0].ReadOnly {
					t.Fatalf("discovery %+v, %v", items, err)
				}
				for _, item := range items {
					result, err := remote.Call(t.Context(), item.Name, []byte(`{"text":"hi"}`))
					var receipt struct {
						Content []json.RawMessage `json:"content"`
						IsError bool              `json:"isError"`
					}
					raw, ok := result.ScriptValue.(json.RawMessage)
					if !ok || json.Unmarshal(raw, &receipt) != nil || receipt.Content == nil || receipt.IsError != result.IsError || result.IsError && result.Content == "" {
						t.Fatalf("%s receipt: %s", item.Name, raw)
					}
					if err != nil || result.IsError != (item.Name == "broken") || (item.Name == "echo" && result.Content != "hi") {
						t.Fatalf("%s: %+v, %v", item.Name, result, err)
					}
				}
			})
		}
	}
}

func TestRemoteCancellationAndRecovery(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sse=%t", sse), func(t *testing.T) {
			server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			entered := make(chan struct{})
			release := make(chan struct{})
			var calls atomic.Int32
			sdk.AddTool(server, &sdk.Tool{Name: "run"}, func(ctx context.Context, _ *sdk.CallToolRequest, in echoInput) (*sdk.CallToolResult, any, error) {
				if calls.Add(1) == 1 {
					close(entered)
					select {
					case <-ctx.Done():
					case <-release:
					}
				}
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.ImageContent{Data: []byte("first"), MIMEType: "image/png"}, &sdk.ImageContent{Data: []byte("second"), MIMEType: "image/png"}}}, nil, nil
			})
			get := func(*http.Request) *sdk.Server { return server }
			var handler http.Handler = sdk.NewStreamableHTTPHandler(get, nil)
			if sse {
				handler = sdk.NewSSEHandler(get, nil)
			}
			upstream := httptest.NewServer(handler)
			defer upstream.Close()
			defer close(release)
			dial := func() *mcp.Remote {
				t.Helper()
				remote, err := mcp.DialRemote(t.Context(), upstream.URL, nil, sse)
				if err != nil {
					t.Fatal(err)
				}
				return remote
			}
			remote := dial()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := remote.Call(ctx, "run", []byte(`{"text":"first"}`))
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("handler not reached: %v", err)
			}
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("canceled call succeeded")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancellation did not release the caller")
			}
			_ = remote.Close()
			if calls.Load() != 1 {
				t.Fatal("canceled call was replayed")
			}
			remote = dial()
			defer remote.Close()
			result, err := remote.Call(t.Context(), "run", []byte(`{"text":"next"}`))
			raw, ok := result.ScriptValue.(json.RawMessage)
			if !ok || strings.Count(string(raw), "image/png") != 2 {
				t.Fatalf("media receipt: %s", raw)
			}
			if err != nil || result.IsError || result.Content != "" || calls.Load() != 2 ||
				string(result.Data) != "first" || len(result.AdditionalImages) != 1 || string(result.AdditionalImages[0].Data) != "second" {
				t.Fatalf("recovery %+v, %v", result, err)
			}
		})
	}
}

func TestRemoteHandshakeDeadline(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sse=%t", sse), func(t *testing.T) {
			unblock := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-unblock:
				}
			}))
			defer upstream.Close()
			defer close(unblock)
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				remote, err := mcp.DialRemote(ctx, upstream.URL, nil, sse)
				if remote != nil {
					_ = remote.Close()
				}
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("handshake error = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("handshake outlived deadline")
			}
		})
	}
}
