package coding

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	wire "clara/pkg/appwire"
	"clara/pkg/model"
	acp "github.com/coder/acp-go-sdk"
)

type suggestionAttempt struct {
	ctx   context.Context
	reply chan string
}

type suggestionFixture struct {
	DemoModel
	attempts chan suggestionAttempt
}

func (m suggestionFixture) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if !model.IsSuggestion(ctx) {
		return m.DemoModel.Generate(ctx, call)
	}
	request := suggestionAttempt{ctx, make(chan string, 1)}
	m.attempts <- request
	select {
	case text, ok := <-request.reply:
		if !ok {
			return nil, io.ErrUnexpectedEOF
		}
		return demoText(text), nil
	case <-ctx.Done():
		return demoText("stale"), nil
	}
}

type suggestionClient struct {
	acp.Client
	suggestions chan acp.SessionNotification
}

// Delay one RPC response while forwarding asynchronous session updates.
type promptResponseGate struct {
	io.Writer
	hold     atomic.Bool
	response chan []byte
}

func (g *promptResponseGate) Write(data []byte) (int, error) {
	if g.hold.Load() && bytes.Contains(data, []byte(`"stopReason"`)) {
		g.response <- bytes.Clone(data)
		return len(data), nil
	}
	return g.Writer.Write(data)
}

func (c suggestionClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	if info := n.Update.SessionInfoUpdate; info != nil && (info.Meta[wire.PromptSuggestionKey] != nil || info.Meta[wire.PromptSuggestionPending] != nil) {
		c.suggestions <- n
	}
	return nil
}

func TestACPPromptSuggestions(t *testing.T) {
	for _, scenario := range []string{"enabled", "suggestions only", "pending only", "old client", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			root := t.TempDir()
			m := suggestionFixture{attempts: make(chan suggestionAttempt, 8)}
			_, h := testHost(t, root, m)
			if scenario == "disabled" {
				h.Config.TUI.PromptSuggestions = new(false)
			}
			agent, peer := net.Pipe()
			output := &promptResponseGate{Writer: agent, response: make(chan []byte, 1)}
			done := make(chan error, 1)
			go func() { done <- h.ServeACP(ctx, agent, output, "test") }()
			defer func() { _ = peer.Close(); _ = agent.Close(); <-done }()
			client := suggestionClient{suggestions: make(chan acp.SessionNotification, 8)}
			conn := acp.NewClientSideConnection(client, peer, peer)
			caps := acp.ClientCapabilities{Meta: map[string]any{wire.Capability: wire.Version}}
			if scenario != "old client" && scenario != "pending only" {
				caps.Meta[wire.PromptSuggestionsCapability] = true
			}
			if scenario != "old client" && scenario != "suggestions only" {
				caps.Meta[wire.PromptSuggestionPending] = true
			}
			init, err := conn.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber, ClientCapabilities: caps})
			if err != nil || init.AgentCapabilities.Meta[wire.PromptSuggestionsCapability] != true || init.AgentCapabilities.Meta[wire.PromptSuggestionPending] != true {
				t.Fatal("missing capability", err)
			}
			created, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
			if err != nil {
				t.Fatal(err)
			}
			sid := created.SessionId
			input := acp.PromptRequest{SessionId: sid, Prompt: []acp.ContentBlock{acp.TextBlock("test")}}
			prompt := func() string {
				t.Helper()
				response, err := conn.Prompt(ctx, input)
				runID, _ := response.Meta[wire.Namespace+"runId"].(string)
				if err != nil || response.StopReason != acp.StopReasonEndTurn || runID == "" {
					t.Fatalf("prompt %+v: %v", response, err)
				}
				pending, present := response.Meta[wire.PromptSuggestionPending]
				if present != (scenario == "enabled") || present && pending != true {
					t.Fatalf("unexpected pending metadata: %+v", response.Meta)
				}
				return runID
			}
			closeSession := func() {
				t.Helper()
				if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: sid}); err != nil {
					t.Fatal(err)
				}
			}
			attempt := func() suggestionAttempt {
				t.Helper()
				select {
				case request := <-m.attempts:
					return request
				case <-ctx.Done():
					t.Fatal("no suggestion request")
					return suggestionAttempt{}
				}
			}
			update := func(text string) string {
				t.Helper()
				select {
				case n := <-client.suggestions:
					meta := n.Update.SessionInfoUpdate.Meta
					runID, _ := meta[wire.Namespace+"runId"].(string)
					pending, reported := meta[wire.PromptSuggestionPending]
					draft, present := meta[wire.PromptSuggestionKey]
					if n.SessionId != sid || runID == "" || reported != (scenario == "enabled") || reported && pending != false ||
						present != (text != "") || present && draft != text {
						t.Fatalf("unexpected update %s %+v", n.SessionId, meta)
					}
					return runID
				case <-ctx.Done():
					t.Fatal("missing suggestion")
					return ""
				}
			}
			cancelled := func(a suggestionAttempt) {
				t.Helper()
				select {
				case <-a.ctx.Done():
				case <-ctx.Done():
					t.Fatal("suggestion not cancelled")
				}
			}
			id := prompt()
			if scenario != "enabled" && scenario != "suggestions only" {
				closeSession()
				if len(m.attempts) != 0 || len(client.suggestions) != 0 {
					t.Fatal("unexpected suggestion")
				}
				return
			}
			// A completed RPC can release its request context before prediction.
			attempt().reply <- "Next message"
			if update("Next message") != id {
				t.Fatal("suggestion does not match completed prompt")
			}
			for _, fail := range []bool{false, true} {
				id = prompt()
				request := attempt()
				if fail {
					close(request.reply)
				} else {
					request.reply <- "null"
				}
				if scenario == "enabled" && update("") != id {
					t.Fatal("end of prediction does not match completed prompt")
				}
				cancelled(request)
			}
			if scenario == "suggestions only" {
				id = prompt()
				attempt().reply <- "Still working"
				if update("Still working") != id {
					t.Fatal("unexpected extra legacy notification")
				}
				closeSession()
				return
			}
			prompt()
			old := attempt()
			prompt()
			cancelled(old)
			pending := attempt()
			if err := conn.Cancel(ctx, acp.CancelNotification{SessionId: sid}); err != nil {
				t.Fatal(err)
			}
			cancelled(pending)
			prompt()
			closed := attempt()
			closeSession()
			cancelled(closed)
			if _, err := conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionId: sid, Cwd: root, McpServers: []acp.McpServer{}}); err != nil {
				t.Fatal(err)
			}
			output.hold.Store(true)
			reply := make(chan acp.PromptResponse, 1)
			go func() {
				response, err := conn.Prompt(ctx, input)
				if err != nil {
					t.Error(err)
				}
				reply <- response
			}()
			attempt().reply <- "After resume"
			earlyID := update("After resume")
			select {
			case data := <-output.response:
				if _, err := agent.Write(data); err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("missing prompt response")
			}
			if response := <-reply; response.StopReason != acp.StopReasonEndTurn || response.Meta[wire.Namespace+"runId"] != earlyID || response.Meta[wire.PromptSuggestionPending] != true {
				t.Fatal("early update does not match resumed prompt", response)
			}
			closeSession()
			if len(client.suggestions) != 0 || len(m.attempts) != 0 {
				t.Fatal("extra prediction or update")
			}
		})
	}
}
