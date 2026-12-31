package messaging_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/roles"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/plan"
)

func TestFaceExpressionValidationAndRunIsolation(t *testing.T) {
	expressions := []string{
		"gentle", "happy", "shy", "surprised", "wink", "concerned", "love", "affirm", "curious", "refuse",
		"laugh", "skeptical", "relieved", "sad",
	}
	for _, resident := range []bool{false, true} {
		name := "ordinary"
		if resident {
			name = "Clara"
		}
		t.Run(name, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := t.Context()
			chat, err := s.Conversations.Create(ctx, "one", name, resident)
			if err != nil {
				t.Fatal(err)
			}
			agenttest.SubmitTest(t, s, chat.ID, "face fixture", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			call := model.ToolCall{ID: "face", Input: `{"expression":"happy"}`}
			if _, err := s.Messages.FaceExpressionTool(j).Run(ctx, call); err == nil {
				t.Fatal("queued run expressed an emotion")
			}
			if _, err := s.Execution.Begin(ctx, j); err != nil {
				t.Fatal(err)
			}
			face := s.Messages.FaceExpressionTool(j)
			if !resident {
				if _, err := face.Run(ctx, call); !errors.Is(err, host.ErrInvalid) {
					t.Fatalf("ordinary conversation expressed an emotion: %v", err)
				}
				agenttest.CountTest(t, 0, s.DB.Event.Query().Where(event.KindEQ(msgcontract.FaceExpressionEventKind)))
				return
			}
			if err := plan.Only(ctx, face.Info(), call); err != nil {
				t.Fatalf("Face unavailable in Plan Mode: %v", err)
			}
			for _, expression := range expressions {
				before := host.Now()
				call.Input = `{"expression":"` + expression + `"}`
				result, err := face.Run(ctx, call)
				if err != nil || result.IsError {
					t.Fatalf("expression %s: %+v %v", expression, result, err)
				}
				var receipt struct {
					Status     string `json:"status"`
					Expression string `json:"expression"`
					ExpiresAt  int64  `json:"expires_at"`
				}
				if err := json.Unmarshal([]byte(result.Content), &receipt); err != nil || receipt.Status != "emitted" || receipt.Expression != expression ||
					receipt.ExpiresAt < before+4000 || receipt.ExpiresAt > host.Now()+4000 {
					t.Fatalf("invalid receipt: %s %v", result.Content, err)
				}
			}
			for _, input := range []string{`{}`, `{"expression":"unknown"}`, `{"expression":"working"}`, `{"expression":"failed"}`, `{"expression":"typing"}`, `{"expression":"happy","target":"other"}`, `{"expression":"happy","duration":60}`} {
				result, err := face.Run(ctx, model.ToolCall{Input: input})
				if err == nil && !result.IsError {
					t.Fatalf("invalid arguments accepted: %s", input)
				}
			}
			call.Input = `{"expression":"happy"}`
			foreign := j
			foreign.Account = "two"
			if _, err := s.Messages.FaceExpressionTool(foreign).Run(ctx, call); err == nil {
				t.Fatal("foreign account expressed an emotion")
			}
			other, err := s.Conversations.Create(ctx, "one", "other", false)
			if err != nil {
				t.Fatal(err)
			}
			foreign = j
			foreign.Conversation = other.ID
			if _, err := s.Messages.FaceExpressionTool(foreign).Run(ctx, call); err == nil {
				t.Fatal("run expressed an emotion in another conversation")
			}
			if err := s.DB.Run.UpdateOneID(j.Turn).SetState(run.StateStopped).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := face.Run(ctx, call); err == nil {
				t.Fatal("stopped run expressed an emotion")
			}
			agenttest.CountTest(t, len(expressions), s.DB.Event.Query().Where(event.KindEQ(msgcontract.FaceExpressionEventKind)))
		})
	}
}

func TestFaceExpressionDoesNotBlockRecovery(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "face", true: "face and external effect"}[mixed], func(t *testing.T) {
			s := agenttest.New(t)
			ctx := t.Context()
			chat, err := s.Conversations.Create(ctx, "one", "Face recovery", true)
			if err != nil {
				t.Fatal(err)
			}
			agenttest.SubmitTest(t, s, chat.ID, "face recovery", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			state, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Execution.Receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			face := s.Messages.FaceExpressionTool(j)
			crash := tool.WithRun(face, func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
				if state.Effects[call.ID] {
					t.Error("Face recorded an uncertain external effect")
				}
				result, err := face.Run(ctx, call)
				cancel()
				return result, err
			})
			language := &agenttest.CapturedPromptModel{Reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
				return agenttest.ResidentPartsStream(
					agenttest.FixtureToolCall("lost-face", msgcontract.FaceExpressionToolName, `{"expression":"wink"}`),
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
				), nil
			}}
			if err := s.Execution.StreamModel(runCtx, j, state, language, []tool.Tool{crash}, func() string { return "local:///" }, roles.ResidentRole); !errors.Is(err, context.Canceled) {
				t.Fatalf("expected interrupted result checkpoint: %v", err)
			}
			recovered, err := s.Execution.Begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if len(recovered.Staged) == 0 || recovered.Effects["lost-face"] || len(recovered.Results) != 0 {
				t.Fatalf("unexpected persisted crash checkpoint: %+v", recovered)
			}
			if mixed {
				recovered.Staged[0].Content = append(recovered.Staged[0].Content,
					model.ToolCallPart{ToolCallID: "external", ToolName: "exec_command", Input: `{"cmd":"write"}`})
				recovered.Effects = map[string]bool{"external": true}
			}
			if unknown := recovered.RecoverPending(); unknown != mixed {
				t.Fatalf("recovery unknown=%v, mixed=%v", unknown, mixed)
			}
			// Only the enclosing script is visible. Recovery settles that call
			// without publishing the transient expression as a separate step.
			call, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindIn("tool", "tool.call")).Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			input, output, err := s.Inspection.ToolCallDetails(ctx, "one", chat.ID, call.ID)
			if err != nil || input.Name != "codemode" || output.Status != "interrupted" {
				t.Fatalf("unexpected recovered script: %+v %+v %v", input, output, err)
			}
			agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("tool.result")))
		})
	}
}

func TestTemporaryAgentLacksFaceToolAndPolicy(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.CreateTemporaryConversation(ctx, "one", "", "face")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "temporary face", "steer")
	language := &agenttest.CapturedPromptModel{Reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
		return agenttest.ResidentTextStream("hello"), nil
	}}
	s.Model = language
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 1 {
		t.Fatalf("expected a single model call, got %d", len(language.Calls))
	}
	call := language.Calls[0]
	if agenttest.PromptTool(call, msgcontract.FaceExpressionToolName) || strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleDeveloper), "<clara__face__set_expression>") {
		t.Fatal("temporary Agent received the Face tool or policy")
	}
}
