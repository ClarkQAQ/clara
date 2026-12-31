package execution_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/model"
)

type longRunFixture struct {
	demo.Fixture
	cancel    context.CancelFunc
	steps     int
	summaries int
}

func (m *longRunFixture) ModelLimits() (int64, int64, []string) {
	return 44_000, 100, []string{"text"}
}

// Exercise cancellation at the blocking checkpoint deterministically.
func (m *longRunFixture) ImageLimits() runtimesettings.ModelLimits {
	var limits runtimesettings.ModelLimits
	if err := limits.Apply(map[string]int64{"background_tokens": 0}); err != nil {
		panic(err)
	}
	return limits
}

func (m *longRunFixture) Generate(context.Context, model.Call) (*model.Response, error) {
	m.summaries++
	return demo.DemoText("Saved task progress."), nil
}

func (m *longRunFixture) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	if !strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleUser), "long task original request") {
		return nil, errors.New("original request was lost")
	}
	if m.cancel != nil && m.summaries > 0 {
		m.cancel()
		return nil, ctx.Err()
	}
	m.steps++
	if m.steps == 105 {
		return agenttest.ResidentTextStream("Long task complete."), nil
	}
	name := "read"
	args := map[string]string{"path": "long-task-probe.txt"}
	if m.steps == 1 {
		name = "write"
		args["content"] = "once"
	} else if m.summaries == 0 {
		args["path"] = "long-content.txt"
	}
	input, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return agenttest.ResidentPartsStream(
		model.StreamPart{
			Type: model.StreamPartTypeToolCall, ID: fmt.Sprintf("long-%d", m.steps),
			ToolCallName: name, ToolCallInput: string(input),
		},
		model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	), nil
}

func TestLongRunCompactsAndResumes(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat, err := s.Conversations.Create(ctx, "one", "Long run fixture", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Blobs.Write(ctx, "one", "/long-content.txt", []byte(strings.Repeat("a", 2048)), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	input := agenttest.SubmitTest(t, s, chat.ID, "long task original request", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	worker, cancel := context.WithCancel(ctx)
	defer cancel()
	first := &longRunFixture{cancel: cancel}
	s.Model = first
	if err := s.Execution.Run(worker, j); !errors.Is(err, context.Canceled) || first.summaries != 1 {
		t.Fatalf("first worker stopped after %d steps and %d summaries: %v", first.steps, first.summaries, err)
	}
	before, err := s.DB.Run.Get(ctx, input.TurnID)
	if err != nil || before.State != run.StateRunning || !strings.Contains(string(before.Checkpoint), "Saved task progress.") {
		t.Fatalf("compacted checkpoint was not left resumable: %v", err)
	}

	restarted := &longRunFixture{steps: first.steps}
	s.Model = restarted
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	after, err := s.DB.Run.Get(ctx, input.TurnID)
	if err != nil || after.State != run.StateCompleted || restarted.steps != 105 || restarted.summaries < 1 {
		t.Fatalf("resumed after %d steps, reached %d steps and %d more summaries: %v", first.steps, restarted.steps, restarted.summaries, err)
	}
	data, err := s.Blobs.Read(ctx, "one", "/long-task-probe.txt")
	if err != nil || string(data) != "once" {
		t.Fatalf("first tool effect was skipped or repeated: %q, %v", data, err)
	}
}
