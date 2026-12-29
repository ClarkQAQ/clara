package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
)

const oldACPScannerBytes = 10 << 20

func TestACPPromptScannerBoundary(t *testing.T) {
	session, err := NewSession(t.Context(), NewAgent(streamAttemptModel{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	expected := strings.Repeat("x", oldACPScannerBytes) + "finish"
	client, id := acpStreamTestClient(t, ACPBinding{Session: session,
		ConfigurePrompt: func(ctx context.Context, req sdk.PromptRequest) (context.Context, AgentStreamCall, error) {
			if req.MessageId == nil || *req.MessageId != "message" || req.Meta["original"] != true || len(req.Prompt) != 2 || req.Prompt[0].Text.Text != expected || req.Prompt[1].Image.Data != "eA==" {
				t.Error("large prompt lost content, ordering, or metadata")
			}
			return ctx, AgentStreamCall{}, ErrPromptHandled
		},
	})
	_, err = client.conn.Prompt(t.Context(), sdk.PromptRequest{SessionId: id, MessageId: new("message"), Meta: map[string]any{"original": true}, Prompt: []sdk.ContentBlock{sdk.TextBlock(expected), sdk.ImageBlock("eA==", "image/png")}})
	if err != nil {
		t.Fatal(err)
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
		Meta:      map[string]any{"padding": strings.Repeat("x", oldACPScannerBytes)},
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
