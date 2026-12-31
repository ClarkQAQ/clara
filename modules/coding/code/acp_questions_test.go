package coding

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	wire "clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tool/question"
	acp "github.com/coder/acp-go-sdk"
)

type questionClient struct {
	acp.Client
	mu      sync.Mutex
	updates []acp.SessionUpdate
	forms   int
}

func (c *questionClient) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updates = append(c.updates, n.Update)
	return nil
}

func (c *questionClient) UnstableCreateElicitation(_ context.Context, req acp.UnstableCreateElicitationRequest) (acp.UnstableCreateElicitationResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forms++
	if c.forms == 1 {
		return acp.NewUnstableCreateElicitationResponseCancel(), nil
	}
	response := acp.NewUnstableCreateElicitationResponseAccept()
	response.Accept.Content = map[string]any{"q0": "Blue", "q1.other": "custom"}
	return response, nil
}

func (c *questionClient) read() (string, wire.QuestionSet, bool, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var body strings.Builder
	var set wire.QuestionSet
	var commands bool
	for _, u := range c.updates {
		if u.AvailableCommandsUpdate != nil {
			commands = len(u.AvailableCommandsUpdate.AvailableCommands) > 0
		}
		if v := u.AgentMessageChunk; v != nil && v.Content.Text != nil {
			body.WriteString(v.Content.Text.Text)
			if g, ok := v.Meta[wire.QuestionGroup]; ok {
				raw, _ := json.Marshal(g)
				_ = json.Unmarshal(raw, &set)
			}
		}
		if v := u.UserMessageChunk; v != nil && v.Content.Text != nil {
			body.WriteString(v.Content.Text.Text)
		}
	}
	return body.String(), set, commands, c.forms
}

func TestACPQuestionClients(t *testing.T) {
	for _, kind := range []string{"text", "form", "rich"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var mu sync.Mutex
			var prompts []string
			root := t.TempDir()
			_, h := testHost(t, root, fixtureModel{reply: func(call model.Call) (*model.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				for i := len(call.Prompt) - 1; i >= 0; i-- {
					if call.Prompt[i].Role == model.MessageRoleUser {
						prompts = append(prompts, session.Text(call.Prompt[i]))
						break
					}
				}
				if len(prompts) == 1 {
					return toolReply(question.Ask, map[string]any{"questions": []question.Question{
						{ID: "color", Text: "Which color?", Options: []string{"Blue", "Green"}},
						{ID: "other", Text: "Which shape?", Options: []string{"Circle"}},
					}}, 1), nil
				}
				return demoText("received"), nil
			}})
			agent, peer := net.Pipe()
			done := make(chan error, 1)
			go func() { done <- h.ServeACP(ctx, agent, agent, "test") }()
			defer func() { _ = peer.Close(); _ = agent.Close(); <-done }()
			client := &questionClient{}
			conn := acp.NewClientSideConnection(client, peer, peer)
			caps := acp.ClientCapabilities{}
			if kind == "form" {
				caps.Elicitation = &acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}}
			}
			if kind == "rich" {
				caps.Meta = map[string]any{wire.Capability: wire.Version, wire.QuestionCapability: true}
			}
			if _, err := conn.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber, ClientCapabilities: caps}); err != nil {
				t.Fatal(err)
			}
			created, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
			if err != nil {
				t.Fatal(err)
			}
			send := func(text string, meta map[string]any) error {
				resp, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: created.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(text)}, Meta: meta})
				if err == nil && resp.StopReason != acp.StopReasonEndTurn {
					t.Fatalf("stop=%s", resp.StopReason)
				}
				return err
			}
			if err = send("ask", nil); err != nil {
				t.Fatal(err)
			}
			body, set, commands, forms := client.read()
			if !strings.Contains(body, "1. Blue") || !strings.Contains(body, "Which shape?") || forms != 0 || commands != (kind == "form") {
				t.Fatalf("published %q commands %v forms %d", body, commands, forms)
			}
			switch kind {
			case "form":
				if err = send("/answer", nil); err != nil {
					t.Fatal(err)
				}
				err = send("/answer", nil)
			case "text":
				err = send("Blue and custom", nil)
			case "rich":
				if len(set.Items) != 2 || !set.Sync || set.ID == "" || set.Items[0].ItemID == "" {
					t.Fatalf("missing group %+v", set)
				}
				meta := map[string]any{wire.QuestionResponse: wire.QuestionSubmission{ID: set.ID, Answers: map[string]string{"color": "Blue", "other": "custom"}}}
				if err = send("", meta); err != nil {
					t.Fatal(err)
				}
				if send("", meta) == nil {
					t.Fatal("accepted duplicate reply")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(prompts) != 2 {
				t.Fatalf("model prompts %v", prompts)
			}
			if kind == "text" {
				if prompts[1] != "Blue and custom" {
					t.Fatal(prompts[1])
				}
			} else {
				replies := question.ParseReplies(prompts[1])
				if len(replies) != 2 || replies[0].Answer != "Blue" || replies[1].Answer != "custom" {
					t.Fatal(prompts[1])
				}
			}
			if _, err := conn.CloseSession(ctx, acp.CloseSessionRequest{SessionId: created.SessionId}); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.LoadSession(ctx, acp.LoadSessionRequest{SessionId: created.SessionId, Cwd: root, McpServers: []acp.McpServer{}}); err != nil {
				t.Fatal(err)
			}
			display, _, _, _ := client.read()
			if strings.Contains(display, "send_user_message_question_reply") || kind != "text" && !strings.Contains(display, "> Which shape?\ncustom") {
				t.Fatal(display)
			}
		})
	}
}
