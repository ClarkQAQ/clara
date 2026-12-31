package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	mcptools "clara/internal/selected/chat/agent/mcp"
	"clara/internal/selected/chat/cloud/roles"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/model"
)

func TestMCPDiscoveryAndToolHandshakeDeadlines(t *testing.T) {
	const short, delay, long = 100 * time.Millisecond, 250 * time.Millisecond, 3 * time.Second
	for _, sse := range []bool{false, true} {
		cfg, calls := agenttest.McpFixture(t, sse)
		t.Run(cfg.MCPTransport, func(t *testing.T) {
			target, err := url.Parse(cfg.Endpoint)
			if err != nil {
				t.Fatal(err)
			}
			var handshakes, invocations atomic.Int32
			proxy := httputil.NewSingleHostReverseProxy(target)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					body, err := io.ReadAll(r.Body)
					r.Body.Close()
					if err != nil {
						return
					}
					r.Body = io.NopCloser(bytes.NewReader(body))
					var message struct{ Method string }
					if err := json.Unmarshal(body, &message); err != nil {
						t.Errorf("MCP request: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					switch message.Method {
					case "initialize":
						handshakes.Add(1)
					case "tools/call":
						invocations.Add(1)
					default:
						proxy.ServeHTTP(w, r)
						return
					}
					select {
					case <-time.After(delay):
					case <-r.Context().Done():
						return
					}
				}
				proxy.ServeHTTP(w, r)
			}))
			defer endpoint.Close()
			cfg.Endpoint = endpoint.URL
			cfg.Limits.MCPTimeout = short
			s := agenttest.New(t)
			agenttest.EnablePaidTool(t, s, cfg)
			ctx := t.Context()
			settings, err := runtimesettings.Open(ctx, s.DB)
			if err != nil {
				t.Fatal(err)
			}
			s.ToolChannels.Settings = settings
			actor := audit.Actor{Identity: "one"}
			system := func(httpTimeout, toolTimeout time.Duration) {
				t.Helper()
				if _, err := settings.Update(ctx, actor, settings.Current().Revision, func(next *runtimesettings.Values) error {
					next.Overrides.HTTPTimeout = httpTimeout
					next.Overrides.ToolTimeout = toolTimeout
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			system(short, long)
			_, catalog, err := s.ToolChannels.AvailableForRun(ctx, "one")
			if err != nil || len(catalog) != 1 {
				t.Fatalf("catalog: %d, %v", len(catalog), err)
			}
			channel := catalog[0]
			override := func(timeout time.Duration) {
				t.Helper()
				channel.Limits.MCPTimeout = timeout
				channel, err = s.ToolChannels.Put(ctx, actor, channel, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			// The RPC supplies the management deadline. Tool calls resolve
			// their own channel and deadline even for the first handshake.
			discover := func(testOnly bool) (int, error) {
				ctx, cancel := context.WithTimeout(ctx, settings.Limits().HTTPTimeout)
				defer cancel()
				items, err := s.ToolChannels.DiscoverMCP(ctx, channel, nil, testOnly)
				return len(items), err
			}
			run := mcptools.New(s.ToolChannels, "one", catalog)
			defer run.Close()
			route := agenttest.KnowledgeFixtureTool(t, run.AppendTools(nil, roles.CodingRole), "mcp__server__route")
			invoke := func(wantSuccess bool) {
				t.Helper()
				before := handshakes.Load()
				n := calls.Load()
				start := time.Now()
				out, err := route.Run(ctx, model.ToolCall{Input: "{}"})
				if err != nil || handshakes.Load() != before+1 {
					t.Fatalf("handshakes %d, result %s, err %v", handshakes.Load()-before, out.Content, err)
				}
				if wantSuccess {
					if out.IsError || !strings.Contains(out.Content, "called route") || calls.Load() != n+1 || time.Since(start) < 2*delay {
						t.Fatalf("incomplete result %q, calls %d", out.Content, calls.Load()-n)
					}
				} else if !out.IsError || !strings.Contains(out.Content, context.DeadlineExceeded.Error()) || calls.Load() != n {
					t.Fatalf("unexpected result %q, calls %d", out.Content, calls.Load()-n)
				}
			}
			invoke(false)
			system(short, short)
			override(long)
			if _, err := discover(true); !errors.Is(err, context.DeadlineExceeded) || handshakes.Load() != 2 || calls.Load() != 0 {
				t.Fatalf("connection test: %v, handshakes %d", err, handshakes.Load())
			}
			invoke(true)
			system(short, long)
			override(0)
			if _, err := discover(false); !errors.Is(err, context.DeadlineExceeded) || handshakes.Load() != 4 || calls.Load() != 1 {
				t.Fatalf("discovery: %v, handshakes %d", err, handshakes.Load())
			}
			invoke(true)
			system(long, short)
			if n, err := discover(false); err != nil || n != len(cfg.MCPTools) || handshakes.Load() != 6 || invocations.Load() != 2 || calls.Load() != 2 {
				t.Fatalf("listing: %d tools, %v, handshakes %d, attempts %d, calls %d", n, err, handshakes.Load(), invocations.Load(), calls.Load())
			}
			rows, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("mcp")).Order(logrow.ByID()).All(ctx)
			if err != nil || len(rows) != 3 || rows[0].State != "failed" || rows[0].Amount != nil || rows[1].State != "succeeded" || rows[2].State != "succeeded" {
				t.Fatalf("settlements %+v, %v", rows, err)
			}
		})
	}
}
