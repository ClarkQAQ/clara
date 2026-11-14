package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

func TestFaceExpressionValidationAndRunIsolation(t *testing.T) {
	expressions := []string{"gentle", "happy", "shy", "surprised", "wink", "concerned", "love", "affirm", "curious", "refuse"}
	for _, resident := range []bool{false, true} {
		name := "ordinary"
		if resident {
			name = "Clara"
		}
		t.Run(name, func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat, err := s.Create(ctx, "one", name, resident)
			if err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, chat.ID, "face fixture", "steer")
			j := nextJob(t, s, chat.ID)
			call := model.ToolCall{ID: "face", Input: `{"expression":"happy"}`}
			if _, err := s.faceExpressionTool(j).Run(ctx, call); err == nil {
				t.Fatal("queued run expressed an emotion")
			}
			if _, err := s.begin(ctx, j); err != nil {
				t.Fatal(err)
			}
			face := s.faceExpressionTool(j)
			if err := tool.PlanOnly(ctx, face.Info(), call); err != nil {
				t.Fatalf("Face unavailable in Plan Mode: %v", err)
			}
			for _, expression := range expressions {
				before := now()
				call.Input = `{"expression":"` + expression + `"}`
				result, err := face.Run(ctx, call)
				if err != nil || result.IsError {
					t.Fatalf("expression %s: %+v %v", expression, result, err)
				}
				var receipt struct {
					Status string `json:"status"`
					faceExpressionEvent
				}
				if err := json.Unmarshal([]byte(result.Content), &receipt); err != nil || receipt.Status != "emitted" || receipt.Expression != expression ||
					receipt.ExpiresAt < before+4000 || receipt.ExpiresAt > now()+4000 {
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
			foreign.account = "two"
			if _, err := s.faceExpressionTool(foreign).Run(ctx, call); err == nil {
				t.Fatal("foreign account expressed an emotion")
			}
			other, err := s.Create(ctx, "one", "other", false)
			if err != nil {
				t.Fatal(err)
			}
			foreign = j
			foreign.conversation = other.ID
			if _, err := s.faceExpressionTool(foreign).Run(ctx, call); err == nil {
				t.Fatal("run expressed an emotion in another conversation")
			}
			if _, err := s.DB.ExecContext(ctx, "UPDATE runs SET state='stopped' WHERE id=?", j.turn); err != nil {
				t.Fatal(err)
			}
			if _, err := face.Run(ctx, call); err == nil {
				t.Fatal("stopped run expressed an emotion")
			}
			var count int
			if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE kind=?", FaceExpressionEventKind).Scan(&count); err != nil || count != len(expressions) {
				t.Fatalf("unexpected Face event count: %d %v", count, err)
			}
		})
	}
}

func TestFaceExpressionDoesNotBlockRecovery(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "face", true: "face and external effect"}[mixed], func(t *testing.T) {
			s := testService(t)
			ctx := t.Context()
			chat, err := s.Create(ctx, "one", "Face recovery", false)
			if err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, chat.ID, "face recovery", "steer")
			j := nextJob(t, s, chat.ID)
			state, err := s.begin(ctx, j)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.receive(ctx, j, state); err != nil {
				t.Fatal(err)
			}
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			face := s.faceExpressionTool(j)
			crash := callTool{Tool: face, invoke: func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
				if state.Effects[call.ID] {
					t.Error("Face recorded an uncertain external effect")
				}
				result, err := face.Run(ctx, call)
				cancel()
				return result, err
			}}
			language := &capturedPromptModel{reply: func(context.Context, model.Call, int) (model.StreamResponse, error) {
				return residentPartsStream(
					model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "lost-face", ToolCallName: faceExpressionToolName, ToolCallInput: `{"expression":"wink"}`},
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
				), nil
			}}
			if err := s.streamModel(runCtx, j, state, language, []tool.Tool{crash}, func() string { return "local:///" }, codingRole); !errors.Is(err, context.Canceled) {
				t.Fatalf("expected interrupted result checkpoint: %v", err)
			}
			recovered, err := s.begin(ctx, j)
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
			if unknown := recovered.recoverPending(); unknown != mixed {
				t.Fatalf("recovery unknown=%v, mixed=%v", unknown, mixed)
			}
			var count int
			if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE turn_id=? AND kind IN ('tool','tool.call','tool.result')", j.turn).Scan(&count); err != nil || count != 0 {
				t.Fatalf("Face leaked tool progress: %d %v", count, err)
			}
		})
	}
}

func TestTemporaryAgentCanExpressEmotion(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.CreateTemporaryConversation(ctx, "one", "", "face")
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "temporary face", "steer")
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if !promptTool(call, faceExpressionToolName) || !strings.Contains(promptLayerText(call, model.MessageRoleDeveloper), "<face_expression>") {
			t.Error("temporary Agent lacks Face tool or guidance")
		}
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "temporary-face", ToolCallName: faceExpressionToolName, ToolCallInput: `{"expression":"happy"}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		return residentTextStream("hello"), nil
	}}
	s.Model = language
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE conversation_id=? AND kind=?", chat.ID, FaceExpressionEventKind).Scan(&count); err != nil || count != 1 {
		t.Fatalf("temporary Face events: %d %v", count, err)
	}
}
