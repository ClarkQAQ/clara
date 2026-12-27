package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

func TestACPPromptScannerBoundary(t *testing.T) {
	const frame = `{"jsonrpc":"2.0","id":9007199254740993,"method":"session/prompt","params":{"sessionId":"test","messageId":"message","_meta":{"original":true},"prompt":[{"type":"text","text":"first"},{"type":"image","mimeType":"image/png","data":"eA=="}]}}`
	for _, size := range []int{acpScannerBytes - 1, acpScannerBytes, acpScannerBytes + 1} {
		line := bytes.Repeat([]byte{' '}, size)
		copy(line, frame)
		line[len(line)-1] = '\n'
		server := &ACPServer{}
		input := &acpInput{server: server, reader: bufio.NewReader(bytes.NewReader(line))}
		got, err := io.ReadAll(input)
		if err != nil {
			t.Fatal(err)
		}
		if size < acpScannerBytes {
			if !bytes.Equal(got, line) || len(server.prompts) != 0 {
				t.Fatal("ordinary request was rewritten")
			}
			continue
		}
		if len(got) >= acpScannerBytes || len(server.prompts) != 1 {
			t.Fatalf("request of %d bytes produced a %d-byte frame", size, len(got))
		}
		var short struct {
			ID     json.RawMessage
			Params sdk.PromptRequest
		}
		if err := json.Unmarshal(got, &short); err != nil {
			t.Fatal(err)
		}
		if string(short.ID) != "9007199254740993" || short.Params.SessionId != "test" {
			t.Fatalf("request identity changed: %s", got)
		}
		req := short.Params
		if err := server.restorePrompt(t.Context(), &req); err != nil {
			t.Fatal(err)
		}
		if req.MessageId == nil || *req.MessageId != "message" || req.Meta["original"] != true || len(req.Meta) != 1 ||
			len(req.Prompt) != 2 || req.Prompt[0].Text.Text != "first" || req.Prompt[1].Image.Data != "eA==" || len(server.prompts) != 0 {
			t.Fatal("request lost metadata, changed order or leaked its payload")
		}
	}
}

func TestACPConcurrentLocalPrompts(t *testing.T) {
	server, err := NewACPServer(ACPServerConfig{Open: func(context.Context, string, string, []sdk.McpServer) (ACPBinding, error) {
		return ACPBinding{}, errors.New("unexpected session open")
	}})
	if err != nil {
		t.Fatal(err)
	}
	var requests []sdk.PromptRequest
	for _, id := range []sdk.SessionId{"alpha", "beta"} {
		server.sessions[id] = acpSession{ACPBinding: ACPBinding{ConfigurePrompt: func(ctx context.Context, req sdk.PromptRequest) (context.Context, AgentStreamCall, error) {
			if req.SessionId != id || len(req.Prompt) != 1 || req.Prompt[0].Text.Text != string(id) {
				t.Errorf("wrong prompt for session %s", id)
			}
			return ctx, AgentStreamCall{}, ErrPromptHandled
		}}}
		line := fmt.Sprintf(`{"id":%q,"method":"session/prompt","params":{"sessionId":%q,"prompt":[{"type":"text","text":%q}]}}`, id, id, id)
		var short struct{ Params sdk.PromptRequest }
		if err := json.Unmarshal(server.shortenPrompt([]byte(line)), &short); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, short.Params)
	}
	var wg sync.WaitGroup
	for _, req := range requests {
		wg.Go(func() {
			if _, err := server.Prompt(t.Context(), req); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(server.prompts) != 0 {
		t.Fatal("payloads retained after dispatch")
	}
}

func TestACPInvalidLargePromptKeepsCurrentRun(t *testing.T) {
	session, err := NewSession(t.Context(), NewAgent(streamAttemptModel{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	active := make(chan context.Context, 1)
	release := make(chan struct{})
	client, id := acpStreamTestClient(t, ACPBinding{
		Session: session,
		ConfigurePrompt: func(ctx context.Context, _ sdk.PromptRequest) (context.Context, AgentStreamCall, error) {
			active <- ctx
			select {
			case <-ctx.Done():
				return ctx, AgentStreamCall{}, ctx.Err()
			case <-release:
				return ctx, AgentStreamCall{}, ErrPromptHandled
			}
		},
	})
	done := make(chan error, 1)
	go func() {
		_, _, err := client.Prompt(t.Context(), id, "continue")
		done <- err
	}()
	var running context.Context
	select {
	case running = <-active:
	case err := <-done:
		t.Fatal("first prompt did not start", err)
	}
	_, err = client.conn.Prompt(t.Context(), sdk.PromptRequest{
		SessionId: id,
		Meta:      map[string]any{"padding": strings.Repeat("x", acpScannerBytes)},
		Prompt:    nil,
	})
	var invalid *sdk.RequestError
	if !errors.As(err, &invalid) || invalid.Code != -32602 {
		t.Errorf("invalid prompt returned %v", err)
	}
	if running.Err() != nil {
		t.Error("invalid prompt interrupted the active request")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal("first prompt did not finish normally", err)
	}
}

func TestACPReleasePendingPrompt(t *testing.T) {
	server := &ACPServer{}
	for _, line := range []string{
		`{"method":"session/prompt","params":{"sessionId":"s"}}`,
		`{"id":null,"method":"session/prompt","params":{"sessionId":"s"}}`,
		`{"id":1,"method":"session/prompt","params":{"prompt":[]}}`,
		`{"id":2,"method":"session/prompt","params":{"sessionId":42}}`,
		`{"id":3,"method":"session/prompt","params":{"sessionId":"s","prompt":null}}`,
		`{"params":{"sessionId":"s","prompt":[{"type":"text","text":2}]},"id":4,"method":"session/prompt"}`,
	} {
		if got := server.shortenPrompt([]byte(line)); len(server.prompts) != 0 || got[len(got)-1] != '\n' {
			t.Fatalf("undispatchable request retained or missing line boundary: %s", got)
		}
	}
	queue := func() sdk.PromptRequest {
		t.Helper()
		short := server.shortenPrompt([]byte(`{"id":"request","method":"session/prompt","params":{"sessionId":"s","prompt":[]}}`))
		var req struct{ Params sdk.PromptRequest }
		if err := json.Unmarshal(short, &req); err != nil || len(server.prompts) != 1 {
			t.Fatal("prompt was not queued", err)
		}
		return req.Params
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := server.Prompt(ctx, queue()); !errors.Is(err, context.Canceled) || len(server.prompts) != 0 {
		t.Fatal("canceled prompt", err)
	}
	queue()
	if err := server.Serve(t.Context(), strings.NewReader(""), io.Discard); err != nil || len(server.prompts) != 0 {
		t.Fatal("connection closed with a retained prompt", err)
	}
}
